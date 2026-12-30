package checkin

import (
	"reflect"
	"testing"

	"github.com/infoflow/infoflow/backend/internal/auth"
)

func TestComputeProjectCheckinAccess(t *testing.T) {
	tests := []struct {
		name      string
		wsRole    string
		pa        auth.ProjectAccess
		isCreator bool
		wantRead  bool
		wantWrite bool
		wantAdmin bool
	}{
		{
			name:      "workspace owner is always admin",
			wsRole:    auth.RoleOwner,
			pa:        auth.ProjectAccess{CanRead: true, CanWrite: true, CanAdmin: true},
			isCreator: false,
			wantRead:  true, wantWrite: true, wantAdmin: true,
		},
		{
			name:      "project admin is admin without being creator",
			wsRole:    auth.RoleMember,
			pa:        auth.ProjectAccess{CanRead: true, CanWrite: true, CanAdmin: true},
			isCreator: false,
			wantRead:  true, wantWrite: true, wantAdmin: true,
		},
		{
			name:      "member creator retains admin while writeable",
			wsRole:    auth.RoleMember,
			pa:        auth.ProjectAccess{CanRead: true, CanWrite: true, CanAdmin: false},
			isCreator: true,
			wantRead:  true, wantWrite: true, wantAdmin: true,
		},
		{
			name:      "member non-creator can write but not admin",
			wsRole:    auth.RoleMember,
			pa:        auth.ProjectAccess{CanRead: true, CanWrite: true, CanAdmin: false},
			isCreator: false,
			wantRead:  true, wantWrite: true, wantAdmin: false,
		},
		{
			name:      "creator downgraded to project viewer loses admin and write",
			wsRole:    auth.RoleMember,
			pa:        auth.ProjectAccess{CanRead: true, CanWrite: false, CanAdmin: false},
			isCreator: true,
			wantRead:  true, wantWrite: false, wantAdmin: false,
		},
		{
			name:      "creator downgraded to workspace guest loses admin and write",
			wsRole:    auth.RoleGuest,
			pa:        auth.ProjectAccess{CanRead: true, CanWrite: false, CanAdmin: false},
			isCreator: true,
			wantRead:  true, wantWrite: false, wantAdmin: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := computeProjectCheckinAccess(tc.wsRole, tc.pa, tc.isCreator)
			if got.canRead != tc.wantRead || got.canWrite != tc.wantWrite || got.canAdmin != tc.wantAdmin {
				t.Fatalf("got (read=%v write=%v admin=%v), want (read=%v write=%v admin=%v)",
					got.canRead, got.canWrite, got.canAdmin, tc.wantRead, tc.wantWrite, tc.wantAdmin)
			}
		})
	}
}

func TestComputeWorkspaceCheckinAccess(t *testing.T) {
	tests := []struct {
		name      string
		wsRole    string
		isCreator bool
		wantOK    bool
		wantAdmin bool
	}{
		{"guest denied even if creator", auth.RoleGuest, true, false, false},
		{"guest denied non-creator", auth.RoleGuest, false, false, false},
		{"owner admin", auth.RoleOwner, false, true, true},
		{"admin admin", auth.RoleAdmin, false, true, true},
		{"member creator admin", auth.RoleMember, true, true, true},
		{"member non-creator write only", auth.RoleMember, false, true, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := computeWorkspaceCheckinAccess(tc.wsRole, tc.isCreator)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if ok && got.canAdmin != tc.wantAdmin {
				t.Fatalf("canAdmin = %v, want %v", got.canAdmin, tc.wantAdmin)
			}
		})
	}
}

func TestParseOptionalDate(t *testing.T) {
	if got, err := parseOptionalDate("  "); err != nil || got != nil {
		t.Fatalf("empty = (%v, %v), want (nil, nil)", got, err)
	}
	if got, err := parseOptionalDate("2026-12-30"); err != nil || got == nil || *got != "2026-12-30" {
		t.Fatalf("valid = (%v, %v), want (2026-12-30, nil)", got, err)
	}
	for _, bad := range []string{"2026/12/30", "30-12-2026", "not-a-date", "2026-13-01"} {
		if _, err := parseOptionalDate(bad); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}
}

func TestUpdateCheckinRequestRemovedDeadHasParts(t *testing.T) {
	typ := reflect.TypeOf(updateCheckinRequest{})
	if _, found := typ.FieldByName("HasParts"); found {
		t.Fatal("dead field HasParts must remain removed from updateCheckinRequest")
	}
}
