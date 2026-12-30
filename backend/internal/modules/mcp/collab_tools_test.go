package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/modules/issue"
	"github.com/infoflow/infoflow/backend/internal/realtime"
)

func TestCollabToolAllowlistValidation(t *testing.T) {
	if _, _, err := validateIntakeFilters("pending", "manual"); err != nil {
		t.Fatalf("valid intake filters rejected: %v", err)
	}
	if _, _, err := validateIntakeFilters("", ""); err != nil {
		t.Fatalf("empty intake filters rejected: %v", err)
	}
	if _, _, err := validateIntakeFilters("bogus", ""); err == nil {
		t.Fatal("expected error for invalid intake status")
	}
	if _, _, err := validateIntakeFilters("pending", "rss"); err == nil {
		t.Fatal("expected error for invalid intake source")
	}

	scope, sg, prio, err := validateMyIssuesFilters("", "", "")
	if err != nil || scope != "assigned" || sg != "" || prio != "" {
		t.Fatalf("unexpected defaults: scope=%q sg=%q prio=%q err=%v", scope, sg, prio, err)
	}
	if _, _, _, err := validateMyIssuesFilters("all", "started", "high"); err != nil {
		t.Fatalf("valid my_issues filters rejected: %v", err)
	}
	if _, _, _, err := validateMyIssuesFilters("team", "", ""); err == nil {
		t.Fatal("expected error for invalid scope")
	}
	if _, _, _, err := validateMyIssuesFilters("assigned", "archived", ""); err == nil {
		t.Fatal("expected error for invalid state_group")
	}
	if _, _, _, err := validateMyIssuesFilters("assigned", "started", "critical"); err == nil {
		t.Fatal("expected error for invalid priority")
	}
}

func TestCollabToolSQLGuards(t *testing.T) {
	for name, sql := range map[string]string{
		"inboxItemsSQL":       inboxItemsSQL,
		"inboxUnreadCountSQL": inboxUnreadCountSQL,
	} {
		if !strings.Contains(sql, "snoozed_until IS NULL OR snoozed_until <= NOW()") {
			t.Fatalf("%s must filter out actively snoozed notifications, got:\n%s", name, sql)
		}
		if !strings.Contains(sql, "project_id IS NULL AND") || !strings.Contains(sql, "<> 'guest'") {
			t.Fatalf("%s must hide workspace-level notifications from guests, got:\n%s", name, sql)
		}
	}

	if !strings.Contains(activeWorkspaceMemberSQL, "u.is_active = TRUE") {
		t.Fatalf("activeWorkspaceMemberSQL must require active user, got:\n%s", activeWorkspaceMemberSQL)
	}
	if !strings.Contains(maxIssuePositionSQL, `COLLATE "C"`) {
		t.Fatalf("maxIssuePositionSQL must use COLLATE \"C\", got:\n%s", maxIssuePositionSQL)
	}
}

func TestAcceptIntakeHelpersAndBrokerWiring(t *testing.T) {
	first := issue.PositionBetween("", "")
	second := issue.PositionBetween(first, "")
	if !(second > first) {
		t.Fatalf("expected PositionBetween(%q, \"\") > %q, got %q", first, first, second)
	}

	u1 := uuid.New()
	u2 := uuid.New()
	got := dedupeUUIDs([]uuid.UUID{u1, uuid.Nil, u2, u1})
	if len(got) != 2 || got[0] != u1 || got[1] != u2 {
		t.Fatalf("dedupeUUIDs = %v, want [%s %s]", got, u1, u2)
	}

	broker := realtime.NewBroker(nil, nil)
	h := NewHandler(nil, nil, "secret", "").WithBroker(broker)
	if h.broker != broker {
		t.Fatal("expected WithBroker to attach broker")
	}
}

func TestCollabToolsRequireDBAndStrictValidation(t *testing.T) {
	ctx := context.Background()
	p := auth.Principal{UserID: uuid.New(), AuthKind: auth.AuthPAT}
	wsID := uuid.New()
	projID := uuid.New()

	t.Run("nil db returns service unavailable", func(t *testing.T) {
		h := NewHandler(nil, nil, "secret", "")
		_, handled, err := h.dispatchCollabTool(ctx, p, "list_inbox", json.RawMessage(`{"workspace_id":"`+wsID.String()+`"}`))
		if !handled {
			t.Fatal("expected list_inbox to be handled")
		}
		var apiErr *httpx.APIError
		if !errors.As(err, &apiErr) || apiErr.Code != "SERVICE_UNAVAILABLE" {
			t.Fatalf("err = %v, want SERVICE_UNAVAILABLE", err)
		}
	})

	t.Run("allowlist errors returned before querying db", func(t *testing.T) {
		h := NewHandler(db.WrapSinglePool(nil), nil, "secret", "")

		_, _, err := h.dispatchCollabTool(ctx, p, "list_intake", json.RawMessage(`{"workspace_id":"`+wsID.String()+`","project_id":"`+projID.String()+`","status":"invalid"}`))
		var inv invalidParamsError
		if !errors.As(err, &inv) {
			t.Fatalf("expected invalidParamsError for invalid status, got %v", err)
		}

		_, _, err = h.dispatchCollabTool(ctx, p, "list_intake", json.RawMessage(`{"workspace_id":"`+wsID.String()+`","project_id":"`+projID.String()+`","source":"invalid"}`))
		if !errors.As(err, &inv) {
			t.Fatalf("expected invalidParamsError for invalid source, got %v", err)
		}

		_, _, err = h.dispatchCollabTool(ctx, p, "list_my_issues", json.RawMessage(`{"workspace_id":"`+wsID.String()+`","scope":"invalid"}`))
		if !errors.As(err, &inv) {
			t.Fatalf("expected invalidParamsError for invalid scope, got %v", err)
		}

		_, _, err = h.dispatchCollabTool(ctx, p, "list_my_issues", json.RawMessage(`{"workspace_id":"`+wsID.String()+`","state_group":"invalid"}`))
		if !errors.As(err, &inv) {
			t.Fatalf("expected invalidParamsError for invalid state_group, got %v", err)
		}

		_, _, err = h.dispatchCollabTool(ctx, p, "list_my_issues", json.RawMessage(`{"workspace_id":"`+wsID.String()+`","priority":"invalid"}`))
		if !errors.As(err, &inv) {
			t.Fatalf("expected invalidParamsError for invalid priority, got %v", err)
		}

		_, _, err = h.dispatchCollabTool(ctx, p, "list_inbox", json.RawMessage(`{"workspace_id":"`+wsID.String()+`","extra":1}`))
		if !errors.As(err, &inv) {
			t.Fatalf("expected invalidParamsError for unknown field, got %v", err)
		}
	})
}
