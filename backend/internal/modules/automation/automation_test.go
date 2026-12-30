package automation

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
)

func TestIsBlockedWebhookAddr(t *testing.T) {
	blocked := []string{
		"127.0.0.1",
		"10.0.0.5",
		"172.16.0.1",
		"192.168.1.1",
		"169.254.169.254",
		"100.64.0.1",
		"0.0.0.0",
		"224.0.0.1",
		"192.0.2.1",
		"198.51.100.1",
		"203.0.113.1",
		"::1",
		"::",
		"::ffff:127.0.0.1",
		"::ffff:169.254.169.254",
		"fc00::1",
		"fe80::1",
		"ff02::1",
		"2001:db8::1",
	}
	for _, s := range blocked {
		addr := netip.MustParseAddr(s)
		if !isBlockedWebhookAddr(addr) {
			t.Errorf("expected %s to be blocked", s)
		}
	}

	if !isBlockedWebhookAddr(netip.Addr{}) {
		t.Error("expected invalid addr to be blocked")
	}
	if !isBlockedWebhookAddr(netip.MustParseAddr("fe80::1%eth0")) {
		t.Error("expected zoned addr to be blocked")
	}

	allowed := []string{
		"8.8.8.8",
		"1.1.1.1",
		"93.184.216.34",
		"2606:2800:220:1:248:1893:25c8:1946",
	}
	for _, s := range allowed {
		addr := netip.MustParseAddr(s)
		if isBlockedWebhookAddr(addr) {
			t.Errorf("expected %s to be allowed", s)
		}
	}
}

func TestValidateWebhookURL(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		raw  string
		ok   bool
	}{
		{"empty", "", false},
		{"file_scheme", "file:///etc/passwd", false},
		{"ftp_scheme", "ftp://8.8.8.8/test", false},
		{"credentials", "https://user:pass@8.8.8.8/hook", false},
		{"loopback_ip", "http://127.0.0.1:8080/hook", false},
		{"metadata_ip", "http://169.254.169.254/latest/meta-data/", false},
		{"private_ip", "http://10.1.2.3/hook", false},
		{"ipv6_loopback", "http://[::1]/hook", false},
		{"too_long", "https://8.8.8.8/" + strings.Repeat("a", 2100), false},
		{"missing_host", "https:///hook", false},
		{"public_ipv4", "https://93.184.216.34/webhook", true},
		{"public_ipv4_uppercase_scheme", "HTTPS://1.1.1.1/hook", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := validateWebhookURL(ctx, tc.raw)
			if tc.ok && err != nil {
				t.Fatalf("expected valid url %q, got error: %v", tc.raw, err)
			}
			if !tc.ok && err == nil {
				t.Fatalf("expected url %q to be rejected, got %q", tc.raw, got)
			}
		})
	}
}

func TestSafeWebhookHTTPClientDisablesRedirects(t *testing.T) {
	client := newSafeWebhookHTTPClient(webhookTimeout)
	if client.CheckRedirect == nil {
		t.Fatal("expected CheckRedirect to be configured")
	}
	if err := client.CheckRedirect(httptest.NewRequest(http.MethodPost, "https://example.com", nil), nil); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("expected ErrUseLastResponse, got %v", err)
	}
}

func TestVerifyTargetAccess(t *testing.T) {
	ctx := context.Background()
	wsID := uuid.New()
	projID := uuid.New()
	userID := uuid.New()

	// Inactive or non-workspace-member rejected.
	err := verifyTargetAccess(ctx, wsID, &projID, userID,
		func(context.Context, uuid.UUID, uuid.UUID) (bool, error) { return false, nil },
		func(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) (auth.ProjectAccess, error) {
			t.Fatal("project access check should not run for inactive/non-member")
			return auth.ProjectAccess{}, nil
		},
	)
	if !errors.Is(err, errInactiveOrNonMember) {
		t.Fatalf("expected errInactiveOrNonMember, got %v", err)
	}

	// Workspace-scoped (nil project) allows active member without project check.
	err = verifyTargetAccess(ctx, wsID, nil, userID,
		func(context.Context, uuid.UUID, uuid.UUID) (bool, error) { return true, nil },
		func(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) (auth.ProjectAccess, error) {
			t.Fatal("project access check should not run when projID is nil")
			return auth.ProjectAccess{}, nil
		},
	)
	if err != nil {
		t.Fatalf("expected nil error for workspace-scoped active member, got %v", err)
	}

	// Project-scoped denies member when GetProjectAccess returns NotFound (private project).
	err = verifyTargetAccess(ctx, wsID, &projID, userID,
		func(context.Context, uuid.UUID, uuid.UUID) (bool, error) { return true, nil },
		func(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) (auth.ProjectAccess, error) {
			return auth.ProjectAccess{}, httpx.NotFound("project not found")
		},
	)
	if !errors.Is(err, errNoProjectAccess) {
		t.Fatalf("expected errNoProjectAccess for 404, got %v", err)
	}

	// Project-scoped denies member when GetProjectAccess returns Forbidden.
	err = verifyTargetAccess(ctx, wsID, &projID, userID,
		func(context.Context, uuid.UUID, uuid.UUID) (bool, error) { return true, nil },
		func(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) (auth.ProjectAccess, error) {
			return auth.ProjectAccess{}, httpx.Forbidden("FORBIDDEN", "denied")
		},
	)
	if !errors.Is(err, errNoProjectAccess) {
		t.Fatalf("expected errNoProjectAccess for 403, got %v", err)
	}

	// Project-scoped denies when CanRead is false.
	err = verifyTargetAccess(ctx, wsID, &projID, userID,
		func(context.Context, uuid.UUID, uuid.UUID) (bool, error) { return true, nil },
		func(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) (auth.ProjectAccess, error) {
			return auth.ProjectAccess{CanRead: false}, nil
		},
	)
	if !errors.Is(err, errNoProjectAccess) {
		t.Fatalf("expected errNoProjectAccess when CanRead=false, got %v", err)
	}

	// Project-scoped propagates unexpected DB errors.
	dbErr := errors.New("connection reset")
	err = verifyTargetAccess(ctx, wsID, &projID, userID,
		func(context.Context, uuid.UUID, uuid.UUID) (bool, error) { return true, nil },
		func(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) (auth.ProjectAccess, error) {
			return auth.ProjectAccess{}, dbErr
		},
	)
	if !errors.Is(err, dbErr) {
		t.Fatalf("expected dbErr to propagate, got %v", err)
	}

	// Project-scoped allows active member with CanRead=true.
	err = verifyTargetAccess(ctx, wsID, &projID, userID,
		func(context.Context, uuid.UUID, uuid.UUID) (bool, error) { return true, nil },
		func(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) (auth.ProjectAccess, error) {
			return auth.ProjectAccess{CanRead: true}, nil
		},
	)
	if err != nil {
		t.Fatalf("expected nil error for authorized user, got %v", err)
	}
}

func TestEvaluateConditions(t *testing.T) {
	data := map[string]any{
		"priority": "High",
		"state_id": "abc-123",
	}
	conds := []Condition{
		{Field: "priority", Op: "eq", Value: "high"},
		{Field: "state_id", Op: "neq", Value: "xyz"},
		{Field: "priority", Op: "in", Value: []any{"urgent", "high"}},
	}
	matched, results := evaluateConditions(conds, data)
	if !matched {
		t.Fatalf("expected all conditions to match, got results=%+v", results)
	}

	condsFail := []Condition{
		{Field: "priority", Op: "in", Value: []any{"low", "none"}},
	}
	matched, _ = evaluateConditions(condsFail, data)
	if matched {
		t.Fatal("expected condition mismatch")
	}
}

func TestValidateConditionsAndActions(t *testing.T) {
	ctx := context.Background()

	if _, err := validateConditions(json.RawMessage(`[{"field":"priority","op":"like","value":"high"}]`)); err == nil {
		t.Fatal("expected invalid op to fail")
	}
	if _, err := validateConditions(json.RawMessage(`[{"field":"priority","op":"in","value":"high"}]`)); err == nil {
		t.Fatal("expected non-array 'in' value to fail")
	}

	validConds, err := validateConditions(json.RawMessage(`[{"field":"priority","op":"eq","value":"urgent"}]`))
	if err != nil || len(validConds) == 0 {
		t.Fatalf("expected valid conditions, got err=%v", err)
	}

	if _, _, err := parseAndValidateActions(ctx, json.RawMessage(`[{"type":"webhook","params":{"url":"http://127.0.0.1/x"}}]`)); err == nil {
		t.Fatal("expected SSRF webhook action to fail")
	}
	if _, _, err := parseAndValidateActions(ctx, json.RawMessage(`[{"type":"set_state","params":{"state_id":"not-a-uuid"}}]`)); err == nil {
		t.Fatal("expected invalid state_id to fail")
	}
	if _, _, err := parseAndValidateActions(ctx, json.RawMessage(`[{"type":"add_label","params":{"label_id":"not-a-uuid"}}]`)); err == nil {
		t.Fatal("expected invalid label_id to fail")
	}
	if _, _, err := parseAndValidateActions(ctx, json.RawMessage(`[{"type":"assign","params":{"user_id":"bad"}}]`)); err == nil {
		t.Fatal("expected invalid assign user_id to fail")
	}
	if _, _, err := parseAndValidateActions(ctx, json.RawMessage(`[{"type":"notify","params":{"user_id":"bad"}}]`)); err == nil {
		t.Fatal("expected invalid notify user_id to fail")
	}
	if _, _, err := parseAndValidateActions(ctx, json.RawMessage(`[{"type":"set_priority","params":{"priority":"critical"}}]`)); err == nil {
		t.Fatal("expected invalid priority to fail")
	}

	uid := uuid.New().String()
	acts, _, err := parseAndValidateActions(ctx, json.RawMessage(`[{"type":"assign","params":{"user_id":"`+uid+`"}},{"type":"assign","params":{"user_id":"unassigned"}}]`))
	if err != nil || len(acts) != 2 {
		t.Fatalf("expected 2 valid actions, got len=%d err=%v", len(acts), err)
	}

	if maxListRules != 500 {
		t.Fatalf("expected maxListRules hard cap 500, got %d", maxListRules)
	}
}
