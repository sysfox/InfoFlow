package workspace

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
)

func TestValidateHandoffTarget(t *testing.T) {
	from := uuid.New()
	other := uuid.New()
	zero := uuid.Nil

	if err := validateHandoffTarget(from, nil); err == nil {
		t.Fatal("expected error for nil target_user_id")
	}
	if err := validateHandoffTarget(from, &zero); err == nil {
		t.Fatal("expected error for zero UUID target_user_id")
	}
	if err := validateHandoffTarget(from, &from); err == nil {
		t.Fatal("expected error for self-handoff")
	}
	if err := validateHandoffTarget(from, &other); err != nil {
		t.Fatalf("unexpected error for valid target: %v", err)
	}
}

func TestHandoffPreview_InvalidIDs(t *testing.T) {
	h := &Handler{}
	r := chi.NewRouter()
	r.Get("/workspaces/{wsId}/members/{userId}/handoff-preview", h.HandoffPreview)

	// Invalid workspace id
	req := httptest.NewRequest(http.MethodGet, "/workspaces/not-a-uuid/members/"+uuid.NewString()+"/handoff-preview", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid wsId, got %d", rec.Code)
	}

	// Invalid user id
	req2 := httptest.NewRequest(http.MethodGet, "/workspaces/"+uuid.NewString()+"/members/bad-user/handoff-preview", nil)
	rec2 := httptest.NewRecorder()
	r.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid userId, got %d", rec2.Code)
	}
}

func TestHandoffMemberIssues_RejectsSelfAndMissingTarget(t *testing.T) {
	h := &Handler{}
	r := chi.NewRouter()
	r.Post("/workspaces/{wsId}/members/{userId}/handoff", h.HandoffMemberIssues)

	wsID := uuid.NewString()
	fromID := uuid.NewString()
	p := auth.Principal{UserID: uuid.New(), Email: "owner@test.local", Name: "Owner"}

	cases := []struct {
		name string
		body string
	}{
		{"missing target", `{}`},
		{"self handoff", `{"target_user_id":"` + fromID + `"}`},
		{"unknown field", `{"target_user_id":"` + uuid.NewString() + `","extra":true}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/workspaces/"+wsID+"/members/"+fromID+"/handoff", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			ctx := auth.ContextWithPrincipal(req.Context(), p)
			req = req.WithContext(ctx)
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("%s: expected 400, got %d: %s", tc.name, rec.Code, rec.Body.String())
			}
		})
	}
}
