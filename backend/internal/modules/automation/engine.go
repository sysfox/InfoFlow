package automation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/realtime"
)

var (
	errInactiveOrNonMember = errors.New("user is not an active workspace member")
	errNoProjectAccess     = errors.New("user does not have access to project")
)

type activeMemberCheckFunc func(ctx context.Context, wsID, userID uuid.UUID) (bool, error)
type projectAccessCheckFunc func(ctx context.Context, wsID, projID, userID uuid.UUID) (auth.ProjectAccess, error)

func isActiveWorkspaceMember(ctx context.Context, mgr *db.Manager, wsID, userID uuid.UUID) (bool, error) {
	var isMember bool
	err := mgr.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM workspace_members wm
			JOIN users u ON u.id = wm.user_id
			WHERE wm.workspace_id = $1 AND wm.user_id = $2 AND u.is_active = TRUE
		)
	`, wsID, userID).Scan(&isMember)
	return isMember, err
}

func verifyTargetAccess(
	ctx context.Context,
	wsID uuid.UUID,
	projID *uuid.UUID,
	userID uuid.UUID,
	checkActive activeMemberCheckFunc,
	checkProject projectAccessCheckFunc,
) error {
	ok, err := checkActive(ctx, wsID, userID)
	if err != nil {
		return err
	}
	if !ok {
		return errInactiveOrNonMember
	}
	if projID != nil {
		pa, err := checkProject(ctx, wsID, *projID, userID)
		if err != nil {
			var apiErr *httpx.APIError
			if errors.As(err, &apiErr) && (apiErr.Status == http.StatusNotFound || apiErr.Status == http.StatusForbidden) {
				return errNoProjectAccess
			}
			return err
		}
		if !pa.CanRead {
			return errNoProjectAccess
		}
	}
	return nil
}

const webhookTimeout = 8 * time.Second

var validPriorities = map[string]bool{
	"urgent": true,
	"high":   true,
	"medium": true,
	"low":    true,
	"none":   true,
}

func stringValue(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case fmt.Stringer:
		return x.String()
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return fmt.Sprint(x)
		}
		return strings.Trim(string(b), `"`)
	}
}

func valuesEqual(actual, expected any) bool {
	if actual == nil && expected == nil {
		return true
	}
	if actual == nil || expected == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(stringValue(actual)), strings.TrimSpace(stringValue(expected)))
}

func evaluateCondition(cond Condition, data map[string]any) ConditionResult {
	var actual any
	if data != nil {
		actual = data[cond.Field]
	}
	matched := false
	switch strings.ToLower(strings.TrimSpace(cond.Op)) {
	case "eq":
		matched = valuesEqual(actual, cond.Value)
	case "neq":
		matched = !valuesEqual(actual, cond.Value)
	case "in":
		if list, ok := cond.Value.([]any); ok {
			for _, item := range list {
				if valuesEqual(actual, item) {
					matched = true
					break
				}
			}
		}
	}
	return ConditionResult{
		Field:    cond.Field,
		Op:       cond.Op,
		Expected: cond.Value,
		Actual:   actual,
		Matched:  matched,
	}
}

func evaluateConditions(conds []Condition, data map[string]any) (bool, []ConditionResult) {
	results := make([]ConditionResult, 0, len(conds))
	allMatched := true
	for _, c := range conds {
		r := evaluateCondition(c, data)
		results = append(results, r)
		if !r.Matched {
			allMatched = false
		}
	}
	return allMatched, results
}

func paramString(params map[string]any, key string) string {
	if params == nil {
		return ""
	}
	raw, ok := params[key]
	if !ok || raw == nil {
		return ""
	}
	s, ok := raw.(string)
	if ok {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(stringValue(raw))
}

func executeAction(ctx context.Context, mgr *db.Manager, broker *realtime.Broker, ev Event, rule Rule, act Action) (string, error) {
	switch act.Type {
	case "assign":
		if ev.IssueID == nil {
			return "", errors.New("assign action requires issue_id")
		}
		rawUser := paramString(act.Params, "user_id")
		var assignee *uuid.UUID
		if rawUser != "" && !strings.EqualFold(rawUser, "unassigned") {
			uid, err := id.Parse(rawUser)
			if err != nil {
				return "", errors.New("invalid assignee user_id")
			}
			err = verifyTargetAccess(
				ctx,
				ev.WorkspaceID,
				ev.ProjectID,
				uid,
				func(c context.Context, wsID, uID uuid.UUID) (bool, error) {
					return isActiveWorkspaceMember(c, mgr, wsID, uID)
				},
				func(c context.Context, wsID, pID, uID uuid.UUID) (auth.ProjectAccess, error) {
					return auth.GetProjectAccess(c, mgr, wsID, pID, uID)
				},
			)
			if err != nil {
				if errors.Is(err, errInactiveOrNonMember) {
					return "", errors.New("assignee is not an active member of the workspace")
				}
				if errors.Is(err, errNoProjectAccess) {
					return "", errors.New("assignee does not have access to the project")
				}
				return "", err
			}
			assignee = &uid
		}
		tag, err := mgr.Exec(ctx, `
			UPDATE issues SET assignee_id = $1, updated_at = NOW()
			WHERE id = $2 AND workspace_id = $3
		`, assignee, *ev.IssueID, ev.WorkspaceID)
		if err != nil {
			return "", err
		}
		if tag.RowsAffected() == 0 {
			return "", errors.New("issue not found")
		}
		if ev.Data == nil {
			ev.Data = map[string]any{}
		}
		if assignee != nil {
			ev.Data["assignee_id"] = assignee.String()
		} else {
			ev.Data["assignee_id"] = ""
		}
		newVal, _ := json.Marshal(ev.Data["assignee_id"])
		_, _ = mgr.Exec(ctx, `
			INSERT INTO issue_activities (id, issue_id, actor_id, action, field, new_value)
			VALUES ($1, $2, NULL, 'updated', 'assignee_id', $3::jsonb)
		`, id.New(), *ev.IssueID, newVal)
		if broker != nil {
			broker.Publish(ctx, realtime.Event{
				Type:        "issue.updated",
				WorkspaceID: ev.WorkspaceID,
				ProjectID:   ev.ProjectID,
				EntityID:    ev.IssueID,
			})
		}
		return "assigned issue", nil

	case "set_state":
		if ev.IssueID == nil {
			return "", errors.New("set_state action requires issue_id")
		}
		stateID, err := id.Parse(paramString(act.Params, "state_id"))
		if err != nil {
			return "", errors.New("invalid state_id")
		}
		var valid bool
		if err := mgr.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1 FROM states s
				JOIN issues i ON i.project_id = s.project_id
				WHERE s.id = $1 AND i.id = $2 AND i.workspace_id = $3
			)
		`, stateID, *ev.IssueID, ev.WorkspaceID).Scan(&valid); err != nil {
			return "", err
		}
		if !valid {
			return "", errors.New("state does not belong to issue project")
		}
		if _, err := mgr.Exec(ctx, `
			UPDATE issues SET state_id = $1, updated_at = NOW()
			WHERE id = $2 AND workspace_id = $3
		`, stateID, *ev.IssueID, ev.WorkspaceID); err != nil {
			return "", err
		}
		if ev.Data == nil {
			ev.Data = map[string]any{}
		}
		ev.Data["state_id"] = stateID.String()
		newVal, _ := json.Marshal(stateID.String())
		_, _ = mgr.Exec(ctx, `
			INSERT INTO issue_activities (id, issue_id, actor_id, action, field, new_value)
			VALUES ($1, $2, NULL, 'state_changed', 'state_id', $3::jsonb)
		`, id.New(), *ev.IssueID, newVal)
		if broker != nil {
			broker.Publish(ctx, realtime.Event{
				Type:        "issue.updated",
				WorkspaceID: ev.WorkspaceID,
				ProjectID:   ev.ProjectID,
				EntityID:    ev.IssueID,
			})
		}
		return "updated issue state", nil

	case "set_priority":
		if ev.IssueID == nil {
			return "", errors.New("set_priority action requires issue_id")
		}
		priority := strings.ToLower(paramString(act.Params, "priority"))
		if !validPriorities[priority] {
			return "", errors.New("invalid priority")
		}
		tag, err := mgr.Exec(ctx, `
			UPDATE issues SET priority = $1, updated_at = NOW()
			WHERE id = $2 AND workspace_id = $3
		`, priority, *ev.IssueID, ev.WorkspaceID)
		if err != nil {
			return "", err
		}
		if tag.RowsAffected() == 0 {
			return "", errors.New("issue not found")
		}
		if ev.Data == nil {
			ev.Data = map[string]any{}
		}
		ev.Data["priority"] = priority
		newVal, _ := json.Marshal(priority)
		_, _ = mgr.Exec(ctx, `
			INSERT INTO issue_activities (id, issue_id, actor_id, action, field, new_value)
			VALUES ($1, $2, NULL, 'updated', 'priority', $3::jsonb)
		`, id.New(), *ev.IssueID, newVal)
		if broker != nil {
			broker.Publish(ctx, realtime.Event{
				Type:        "issue.updated",
				WorkspaceID: ev.WorkspaceID,
				ProjectID:   ev.ProjectID,
				EntityID:    ev.IssueID,
			})
		}
		return "set priority to " + priority, nil

	case "add_label":
		if ev.IssueID == nil {
			return "", errors.New("add_label action requires issue_id")
		}
		labelID, err := id.Parse(paramString(act.Params, "label_id"))
		if err != nil {
			return "", errors.New("invalid label_id")
		}
		var valid bool
		if err := mgr.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1 FROM labels l
				JOIN issues i ON i.project_id = l.project_id
				WHERE l.id = $1 AND i.id = $2 AND i.workspace_id = $3
			)
		`, labelID, *ev.IssueID, ev.WorkspaceID).Scan(&valid); err != nil {
			return "", err
		}
		if !valid {
			return "", errors.New("label does not belong to issue project")
		}
		if _, err := mgr.Exec(ctx, `
			INSERT INTO issue_labels (issue_id, label_id) VALUES ($1, $2)
			ON CONFLICT (issue_id, label_id) DO NOTHING
		`, *ev.IssueID, labelID); err != nil {
			return "", err
		}
		if ev.Data == nil {
			ev.Data = map[string]any{}
		}
		newVal, _ := json.Marshal(labelID.String())
		_, _ = mgr.Exec(ctx, `
			INSERT INTO issue_activities (id, issue_id, actor_id, action, field, new_value)
			VALUES ($1, $2, NULL, 'updated', 'label_id', $3::jsonb)
		`, id.New(), *ev.IssueID, newVal)
		if broker != nil {
			broker.Publish(ctx, realtime.Event{
				Type:        "issue.updated",
				WorkspaceID: ev.WorkspaceID,
				ProjectID:   ev.ProjectID,
				EntityID:    ev.IssueID,
			})
		}
		return "added label", nil

	case "notify":
		targetRaw := paramString(act.Params, "user_id")
		var targetUserID uuid.UUID
		if targetRaw != "" {
			uid, err := id.Parse(targetRaw)
			if err != nil {
				return "", errors.New("invalid notify user_id")
			}
			targetUserID = uid
		} else if ev.IssueID != nil {
			target := strings.ToLower(paramString(act.Params, "target"))
			var found *uuid.UUID
			var err error
			if target == "reporter" {
				err = mgr.QueryRow(ctx, `SELECT reporter_id FROM issues WHERE id = $1 AND workspace_id = $2`, *ev.IssueID, ev.WorkspaceID).Scan(&found)
			} else {
				err = mgr.QueryRow(ctx, `SELECT assignee_id FROM issues WHERE id = $1 AND workspace_id = $2`, *ev.IssueID, ev.WorkspaceID).Scan(&found)
			}
			if err != nil {
				return "", err
			}
			if found == nil {
				return "notify skipped (no target user)", nil
			}
			targetUserID = *found
		} else {
			return "", errors.New("notify action requires user_id or issue_id")
		}

		if err := verifyTargetAccess(
			ctx,
			ev.WorkspaceID,
			ev.ProjectID,
			targetUserID,
			func(c context.Context, wsID, uID uuid.UUID) (bool, error) {
				return isActiveWorkspaceMember(c, mgr, wsID, uID)
			},
			func(c context.Context, wsID, pID, uID uuid.UUID) (auth.ProjectAccess, error) {
				return auth.GetProjectAccess(c, mgr, wsID, pID, uID)
			},
		); err != nil {
			if errors.Is(err, errInactiveOrNonMember) {
				return "", errors.New("notification recipient is not an active workspace member")
			}
			if errors.Is(err, errNoProjectAccess) {
				return "", errors.New("notification recipient does not have access to the project")
			}
			return "", err
		}

		title := paramString(act.Params, "title")
		if title == "" {
			title = "Automation: " + rule.Name
		}
		body := paramString(act.Params, "body")
		notifID := id.New()
		if _, err := mgr.Exec(ctx, `
			INSERT INTO notifications (id, workspace_id, project_id, user_id, actor_id, kind, entity_type, entity_id, title, body)
			VALUES ($1, $2, $3, $4, $5, 'system', 'issue', $6, $7, $8)
		`, notifID, ev.WorkspaceID, ev.ProjectID, targetUserID, ev.ActorID, ev.IssueID, title, body); err != nil {
			return "", err
		}
		if broker != nil {
			broker.Publish(ctx, realtime.Event{
				Type:         "notification.created",
				WorkspaceID:  ev.WorkspaceID,
				ProjectID:    ev.ProjectID,
				EntityID:     &notifID,
				TargetUserID: &targetUserID,
			})
		}
		return "sent notification", nil

	case "webhook":
		rawURL := paramString(act.Params, "url")
		safeURL, err := validateWebhookURL(ctx, rawURL)
		if err != nil {
			return "", fmt.Errorf("webhook blocked: %w", err)
		}
		payload, err := json.Marshal(map[string]any{
			"rule_id":      rule.ID,
			"rule_name":    rule.Name,
			"workspace_id": ev.WorkspaceID,
			"project_id":   ev.ProjectID,
			"issue_id":     ev.IssueID,
			"trigger":      ev.Trigger,
			"data":         ev.Data,
			"timestamp":    time.Now().UTC().Format(time.RFC3339),
		})
		if err != nil {
			return "", err
		}
		reqCtx, cancel := context.WithTimeout(ctx, webhookTimeout)
		defer cancel()
		req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, safeURL, bytes.NewReader(payload))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "InfoFlow-Automation/1.0")
		req.Header.Set("X-InfoFlow-Event", ev.Trigger)

		client := newSafeWebhookHTTPClient(webhookTimeout)
		resp, err := client.Do(req)
		if err != nil {
			return "", fmt.Errorf("webhook request failed: %w", err)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		if resp.StatusCode >= 300 || resp.StatusCode < 200 {
			return "", fmt.Errorf("webhook returned HTTP %d", resp.StatusCode)
		}
		return fmt.Sprintf("webhook delivered (HTTP %d)", resp.StatusCode), nil

	default:
		return "", fmt.Errorf("unsupported action type: %s", act.Type)
	}
}

func recordLog(ctx context.Context, mgr *db.Manager, ruleID, wsID uuid.UUID, issueID *uuid.UUID, trigger, status, summary, errMsg string, durationMS int) {
	if durationMS < 0 {
		durationMS = 0
	}
	_, _ = mgr.Exec(ctx, `
		INSERT INTO automation_logs (id, rule_id, workspace_id, issue_id, trigger_event, status, summary, error_message, duration_ms)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
	`, id.New(), ruleID, wsID, issueID, trigger, status, summary, errMsg, durationMS)
}

// Dispatch evaluates enabled automation rules matching ev and executes their actions,
// recording execution logs in automation_logs.
func Dispatch(ctx context.Context, mgr *db.Manager, broker *realtime.Broker, ev Event) error {
	if mgr == nil || ev.WorkspaceID == uuid.Nil || ev.Trigger == "" {
		return nil
	}
	if ev.Data == nil {
		ev.Data = make(map[string]any)
	}
	rows, err := mgr.Query(ctx, `
		SELECT id, workspace_id, project_id, name, description, trigger_event, conditions, actions, is_enabled
		FROM automation_rules
		WHERE workspace_id = $1
		  AND trigger_event = $2
		  AND is_enabled = TRUE
		  AND (project_id IS NULL OR ($3::uuid IS NOT NULL AND project_id = $3))
		ORDER BY created_at ASC
	`, ev.WorkspaceID, ev.Trigger, ev.ProjectID)
	if err != nil {
		return err
	}
	defer rows.Close()

	rules := make([]Rule, 0)
	for rows.Next() {
		var r Rule
		var condBytes, actBytes []byte
		if scanErr := rows.Scan(
			&r.ID, &r.WorkspaceID, &r.ProjectID, &r.Name, &r.Description,
			&r.TriggerEvent, &condBytes, &actBytes, &r.IsEnabled,
		); scanErr != nil {
			return scanErr
		}
		r.Conditions = json.RawMessage(condBytes)
		r.Actions = json.RawMessage(actBytes)
		rules = append(rules, r)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	for _, rule := range rules {
		start := time.Now()
		var conds []Condition
		if len(rule.Conditions) > 0 {
			if err := json.Unmarshal(rule.Conditions, &conds); err != nil {
				recordLog(ctx, mgr, rule.ID, ev.WorkspaceID, ev.IssueID, ev.Trigger, "failed", "invalid conditions JSON", err.Error(), int(time.Since(start).Milliseconds()))
				continue
			}
		}
		matched, _ := evaluateConditions(conds, ev.Data)
		if !matched {
			recordLog(ctx, mgr, rule.ID, ev.WorkspaceID, ev.IssueID, ev.Trigger, "skipped", "conditions not matched", "", int(time.Since(start).Milliseconds()))
			continue
		}

		var actions []Action
		if len(rule.Actions) > 0 {
			if err := json.Unmarshal(rule.Actions, &actions); err != nil {
				recordLog(ctx, mgr, rule.ID, ev.WorkspaceID, ev.IssueID, ev.Trigger, "failed", "invalid actions JSON", err.Error(), int(time.Since(start).Milliseconds()))
				continue
			}
		}

		summaries := make([]string, 0, len(actions))
		var firstErr error
		for _, act := range actions {
			s, actErr := executeAction(ctx, mgr, broker, ev, rule, act)
			if s != "" {
				summaries = append(summaries, s)
			}
			if actErr != nil {
				firstErr = actErr
				break
			}
		}
		dur := int(time.Since(start).Milliseconds())
		status := "succeeded"
		errMsg := ""
		if firstErr != nil {
			status = "failed"
			errMsg = firstErr.Error()
		}
		summary := strings.Join(summaries, "; ")
		if summary == "" {
			if status == "succeeded" {
				summary = "no actions configured"
			} else {
				summary = "action failed"
			}
		}
		_, _ = mgr.Exec(ctx, `
			UPDATE automation_rules SET run_count = run_count + 1, last_run_at = NOW(), updated_at = NOW()
			WHERE id = $1
		`, rule.ID)
		recordLog(ctx, mgr, rule.ID, ev.WorkspaceID, ev.IssueID, ev.Trigger, status, summary, errMsg, dur)
		if broker != nil {
			broker.Publish(ctx, realtime.Event{
				Type:        "automation.executed",
				WorkspaceID: ev.WorkspaceID,
				ProjectID:   rule.ProjectID,
				EntityID:    &rule.ID,
			})
		}
	}
	return nil
}
