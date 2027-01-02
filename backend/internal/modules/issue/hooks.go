package issue

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/modules/automation"
	"github.com/infoflow/infoflow/backend/internal/modules/inbox"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const insertIssueWatcherSQL = `INSERT INTO issue_watchers (issue_id, user_id) VALUES ($1, $2) ON CONFLICT (issue_id, user_id) DO NOTHING`

type issueWatcherExecer interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
}

func addIssueWatcher(ctx context.Context, ex issueWatcherExecer, issueID, userID uuid.UUID) error {
	if ex == nil || issueID == uuid.Nil || userID == uuid.Nil {
		return nil
	}
	_, err := ex.Exec(ctx, insertIssueWatcherSQL, issueID, userID)
	return err
}

type recipientRowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

const userActiveCheckSQL = `SELECT is_active FROM users WHERE id = $1`

func canNotifyUserForProject(
	ctx context.Context,
	q recipientRowQuerier,
	hasProjectAccess func(ctx context.Context, wsID, projID, userID uuid.UUID) bool,
	wsID, projID, userID uuid.UUID,
) bool {
	if q == nil || userID == uuid.Nil {
		return false
	}
	var isActive bool
	if err := q.QueryRow(ctx, userActiveCheckSQL, userID).Scan(&isActive); err != nil || !isActive {
		return false
	}
	if hasProjectAccess == nil {
		return false
	}
	return hasProjectAccess(ctx, wsID, projID, userID)
}

func (h *Handler) canNotifyIssueRecipient(ctx context.Context, wsID, projID, userID uuid.UUID) bool {
	if h.db == nil {
		return false
	}
	return canNotifyUserForProject(ctx, h.db, func(ctx context.Context, wsID, projID, userID uuid.UUID) bool {
		_, err := auth.GetProjectAccess(ctx, h.db, wsID, projID, userID)
		return err == nil
	}, wsID, projID, userID)
}

func (h *Handler) notifyIssueWatchers(ctx context.Context, wsID, projID, issueID, actorID uuid.UUID, kind, title, body string, exclude ...uuid.UUID) {
	rows, err := h.db.Query(ctx, `
		SELECT user_id FROM issue_watchers WHERE issue_id = $1
	`, issueID)
	if err != nil {
		slog.Warn("failed to load issue watchers for notification", "issue_id", issueID, "err", err)
		return
	}
	skip := make(map[uuid.UUID]struct{}, len(exclude)+1)
	skip[actorID] = struct{}{}
	for _, id := range exclude {
		if id != uuid.Nil {
			skip[id] = struct{}{}
		}
	}
	watchers := make([]uuid.UUID, 0)
	for rows.Next() {
		var uid uuid.UUID
		if scanErr := rows.Scan(&uid); scanErr != nil {
			rows.Close()
			slog.Warn("failed to scan issue watcher", "issue_id", issueID, "err", scanErr)
			return
		}
		if _, ok := skip[uid]; ok {
			continue
		}
		watchers = append(watchers, uid)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		slog.Warn("issue watchers iteration failed", "issue_id", issueID, "err", err)
		return
	}
	for _, uid := range watchers {
		if !h.canNotifyIssueRecipient(ctx, wsID, projID, uid) {
			continue
		}
		if _, err := inbox.Notify(ctx, h.db, h.broker, inbox.NotifyInput{
			WorkspaceID: wsID,
			ProjectID:   &projID,
			UserID:      uid,
			ActorID:     &actorID,
			Kind:        kind,
			EntityType:  inbox.EntityIssue,
			EntityID:    &issueID,
			Title:       title,
			Body:        body,
		}); err != nil {
			slog.Warn("watcher notify failed", "issue_id", issueID, "user_id", uid, "err", err)
		}
	}
}

func (h *Handler) dispatchAutomationAsync(events ...automation.Event) {
	if len(events) == 0 {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		for _, ev := range events {
			if err := automation.Dispatch(ctx, h.db, h.broker, ev); err != nil {
				slog.Warn("automation dispatch failed", "trigger", ev.Trigger, "ws_id", ev.WorkspaceID, "err", err)
			}
		}
	}()
}

func (h *Handler) afterIssueCreated(ctx context.Context, wsID, projID, issueID, actorID uuid.UUID, identifier, title, desc string, stateID uuid.UUID, priority string, assigneeID *uuid.UUID) {
	if assigneeID != nil && h.canNotifyIssueRecipient(ctx, wsID, projID, *assigneeID) {
		if _, err := inbox.Notify(ctx, h.db, h.broker, inbox.NotifyInput{
			WorkspaceID: wsID,
			ProjectID:   &projID,
			UserID:      *assigneeID,
			ActorID:     &actorID,
			Kind:        inbox.KindAssigned,
			EntityType:  inbox.EntityIssue,
			EntityID:    &issueID,
			Title:       fmt.Sprintf("Assigned to %s: %s", identifier, title),
		}); err != nil {
			slog.Warn("issue create assign notify failed", "issue_id", issueID, "err", err)
		}
	}
	if strings.TrimSpace(desc) != "" {
		if _, err := inbox.ResolveAndNotifyMentions(ctx, h.db, h.broker, inbox.MentionInput{
			WorkspaceID: wsID,
			ProjectID:   &projID,
			ActorID:     &actorID,
			Text:        desc,
			EntityType:  inbox.EntityIssue,
			EntityID:    &issueID,
			Title:       fmt.Sprintf("Mentioned in %s: %s", identifier, title),
		}); err != nil {
			slog.Warn("issue create mention notify failed", "issue_id", issueID, "err", err)
		}
	}

	assigneeStr := ""
	if assigneeID != nil {
		assigneeStr = assigneeID.String()
	}
	data := map[string]any{
		"identifier":  identifier,
		"title":       title,
		"description": desc,
		"state_id":    stateID.String(),
		"priority":    priority,
		"assignee_id": assigneeStr,
	}
	events := []automation.Event{
		{
			WorkspaceID: wsID,
			ProjectID:   &projID,
			IssueID:     &issueID,
			ActorID:     &actorID,
			Trigger:     "issue.created",
			Data:        data,
		},
	}
	if assigneeID != nil {
		events = append(events, automation.Event{
			WorkspaceID: wsID,
			ProjectID:   &projID,
			IssueID:     &issueID,
			ActorID:     &actorID,
			Trigger:     "issue.assigned",
			Data:        data,
		})
	}
	h.dispatchAutomationAsync(events...)
}

func (h *Handler) afterIssueUpdated(ctx context.Context, wsID, projID, issueID, actorID uuid.UUID, identifier, newTitle, oldDesc, newDesc string, oldStateID, newStateID uuid.UUID, oldPriority, newPriority string, oldAssigneeID, newAssigneeID *uuid.UUID) {
	exclude := make([]uuid.UUID, 0, 2)
	assigneeChanged := !equalUUIDPtr(oldAssigneeID, newAssigneeID)
	if assigneeChanged && newAssigneeID != nil {
		exclude = append(exclude, *newAssigneeID)
		if h.canNotifyIssueRecipient(ctx, wsID, projID, *newAssigneeID) {
			if _, err := inbox.Notify(ctx, h.db, h.broker, inbox.NotifyInput{
				WorkspaceID: wsID,
				ProjectID:   &projID,
				UserID:      *newAssigneeID,
				ActorID:     &actorID,
				Kind:        inbox.KindAssigned,
				EntityType:  inbox.EntityIssue,
				EntityID:    &issueID,
				Title:       fmt.Sprintf("Assigned to %s: %s", identifier, newTitle),
			}); err != nil {
				slog.Warn("issue update assign notify failed", "issue_id", issueID, "err", err)
			}
		}
	}

	stateChanged := newStateID != oldStateID
	if stateChanged {
		h.notifyIssueWatchers(ctx, wsID, projID, issueID, actorID, inbox.KindStateChanged, fmt.Sprintf("State changed on %s: %s", identifier, newTitle), "", exclude...)
	}

	if newDesc != oldDesc && strings.TrimSpace(newDesc) != "" {
		if _, err := inbox.ResolveAndNotifyMentions(ctx, h.db, h.broker, inbox.MentionInput{
			WorkspaceID: wsID,
			ProjectID:   &projID,
			ActorID:     &actorID,
			Text:        newDesc,
			EntityType:  inbox.EntityIssue,
			EntityID:    &issueID,
			Title:       fmt.Sprintf("Mentioned in %s: %s", identifier, newTitle),
		}); err != nil {
			slog.Warn("issue update mention notify failed", "issue_id", issueID, "err", err)
		}
	}

	oldAssigneeStr, newAssigneeStr := "", ""
	if oldAssigneeID != nil {
		oldAssigneeStr = oldAssigneeID.String()
	}
	if newAssigneeID != nil {
		newAssigneeStr = newAssigneeID.String()
	}
	data := map[string]any{
		"identifier":      identifier,
		"title":           newTitle,
		"description":     newDesc,
		"state_id":        newStateID.String(),
		"old_state_id":    oldStateID.String(),
		"priority":        newPriority,
		"old_priority":    oldPriority,
		"assignee_id":     newAssigneeStr,
		"old_assignee_id": oldAssigneeStr,
	}
	events := []automation.Event{
		{
			WorkspaceID: wsID,
			ProjectID:   &projID,
			IssueID:     &issueID,
			ActorID:     &actorID,
			Trigger:     "issue.updated",
			Data:        data,
		},
	}
	if stateChanged {
		events = append(events, automation.Event{
			WorkspaceID: wsID,
			ProjectID:   &projID,
			IssueID:     &issueID,
			ActorID:     &actorID,
			Trigger:     "issue.state_changed",
			Data:        data,
		})
	}
	if assigneeChanged {
		events = append(events, automation.Event{
			WorkspaceID: wsID,
			ProjectID:   &projID,
			IssueID:     &issueID,
			ActorID:     &actorID,
			Trigger:     "issue.assigned",
			Data:        data,
		})
	}
	h.dispatchAutomationAsync(events...)
}

func (h *Handler) afterCommentCreated(ctx context.Context, wsID, projID, issueID, commentID, actorID uuid.UUID, body string) {
	var identifier, title string
	if err := h.db.QueryRow(ctx, `SELECT identifier, title FROM issues WHERE id = $1 AND project_id = $2`, issueID, projID).Scan(&identifier, &title); err != nil {
		slog.Warn("failed to load issue metadata for comment hooks", "issue_id", issueID, "err", err)
	}
	notifTitle := "New comment"
	if identifier != "" {
		notifTitle = fmt.Sprintf("Comment on %s: %s", identifier, title)
	}

	mentioned, err := inbox.ResolveAndNotifyMentions(ctx, h.db, h.broker, inbox.MentionInput{
		WorkspaceID: wsID,
		ProjectID:   &projID,
		ActorID:     &actorID,
		Text:        body,
		EntityType:  inbox.EntityIssue,
		EntityID:    &issueID,
		Title:       fmt.Sprintf("Mentioned in %s: %s", identifier, title),
		Body:        body,
	})
	if err != nil {
		slog.Warn("comment mention notify failed", "issue_id", issueID, "err", err)
	}
	h.notifyIssueWatchers(ctx, wsID, projID, issueID, actorID, inbox.KindComment, notifTitle, body, mentioned...)

	h.dispatchAutomationAsync(automation.Event{
		WorkspaceID: wsID,
		ProjectID:   &projID,
		IssueID:     &issueID,
		ActorID:     &actorID,
		Trigger:     "issue.commented",
		Data: map[string]any{
			"identifier": identifier,
			"title":      title,
			"comment_id": commentID.String(),
			"body":       body,
		},
	})
}
