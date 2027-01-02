package auth

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestNormalizeTokenScopes(t *testing.T) {
	cases := []struct {
		name    string
		in      []string
		want    []string
		wantErr bool
	}{
		{"nil defaults to wildcard", nil, []string{"*"}, false},
		{"empty defaults to wildcard", []string{}, []string{"*"}, false},
		{"dedupes and lowercases", []string{"READ", " write ", "read"}, []string{"read", "write"}, false},
		{"wildcard collapses list", []string{"read", "*", "nodes"}, []string{"*"}, false},
		{"unknown scope rejected", []string{"read", "superadmin"}, nil, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeTokenScopes(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %v, got nil", tc.in)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestHasScopeAndRequireScope(t *testing.T) {
	session := Principal{UserID: uuid.New(), AuthKind: AuthCookie}
	legacyPAT := Principal{UserID: uuid.New(), AuthKind: AuthPAT}
	wildcardPAT := Principal{UserID: uuid.New(), AuthKind: AuthPAT, Scopes: []string{"*"}}
	readPAT := Principal{UserID: uuid.New(), AuthKind: AuthPAT, Scopes: []string{"read"}}
	writePAT := Principal{UserID: uuid.New(), AuthKind: AuthPAT, Scopes: []string{"write"}}
	nodesPAT := Principal{UserID: uuid.New(), AuthKind: AuthPAT, Scopes: []string{"nodes"}}

	if !HasScope(session, ScopeAdmin) {
		t.Fatal("session should satisfy any scope")
	}
	if !HasScope(legacyPAT, ScopeAdmin) {
		t.Fatal("legacy PAT with empty scopes should default to full access")
	}
	if !HasScope(wildcardPAT, ScopeCompute) {
		t.Fatal("wildcard PAT should satisfy any scope")
	}
	if !HasScope(readPAT, ScopeRead) || HasScope(readPAT, ScopeWrite) {
		t.Fatal("read PAT should allow read and deny write")
	}
	if !HasScope(writePAT, ScopeRead) || !HasScope(writePAT, ScopeWrite) {
		t.Fatal("write PAT should imply read")
	}
	if !HasScope(nodesPAT, ScopeNodes) || HasScope(nodesPAT, ScopePrinters) {
		t.Fatal("nodes PAT should allow nodes and deny printers")
	}

	h := RequireScope(ScopeWrite)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// Unauthenticated -> 401
	recUnauth := httptest.NewRecorder()
	h.ServeHTTP(recUnauth, httptest.NewRequest(http.MethodPost, "/", nil))
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauth: got %d, want 401", recUnauth.Code)
	}

	// Read-only PAT on write endpoint -> 403 INSUFFICIENT_SCOPE
	reqRead := httptest.NewRequest(http.MethodPost, "/", nil)
	reqRead = reqRead.WithContext(ContextWithPrincipal(reqRead.Context(), readPAT))
	recRead := httptest.NewRecorder()
	h.ServeHTTP(recRead, reqRead)
	if recRead.Code != http.StatusForbidden || !strings.Contains(recRead.Body.String(), "INSUFFICIENT_SCOPE") {
		t.Fatalf("read PAT on write: got %d %s, want 403 INSUFFICIENT_SCOPE", recRead.Code, recRead.Body.String())
	}

	// Write PAT on write endpoint -> 200
	reqWrite := httptest.NewRequest(http.MethodPost, "/", nil)
	reqWrite = reqWrite.WithContext(ContextWithPrincipal(reqWrite.Context(), writePAT))
	recWrite := httptest.NewRecorder()
	h.ServeHTTP(recWrite, reqWrite)
	if recWrite.Code != http.StatusOK {
		t.Fatalf("write PAT on write: got %d, want 200", recWrite.Code)
	}
}
