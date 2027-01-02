package channel

import (
	"testing"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
)

func TestDMChannelSlugCanonical(t *testing.T) {
	a := uuid.MustParse("00000000-0000-0000-0000-000000000002")
	b := uuid.MustParse("00000000-0000-0000-0000-000000000001")

	s1 := dmChannelSlug(a, b)
	s2 := dmChannelSlug(b, a)
	if s1 != s2 {
		t.Fatalf("slug must be symmetric: %q != %q", s1, s2)
	}
	want := "dm:00000000-0000-0000-0000-000000000001:00000000-0000-0000-0000-000000000002"
	if s1 != want {
		t.Fatalf("slug = %q, want %q", s1, want)
	}

	p1, p2, ok := parseDMParticipants(s1)
	if !ok || p1 != b || p2 != a {
		t.Fatalf("parseDMParticipants(%q) = (%v, %v, %v)", s1, p1, p2, ok)
	}
	if _, _, ok := parseDMParticipants("general"); ok {
		t.Fatal("non-dm slug must not parse")
	}
	if _, _, ok := parseDMParticipants("dm:not-a-uuid:also-bad"); ok {
		t.Fatal("invalid uuid slug must not parse")
	}
}

func TestComputeDMChannelAccess(t *testing.T) {
	alice := uuid.New()
	bob := uuid.New()
	carol := uuid.New()
	slug := dmChannelSlug(alice, bob)

	if acc, ok := computeDMChannelAccess(auth.RoleMember, slug, alice); !ok || !acc.canRead || !acc.canWrite || !acc.canAdmin {
		t.Fatalf("participant alice should have full access, got (%+v, %v)", acc, ok)
	}
	if acc, ok := computeDMChannelAccess(auth.RoleMember, slug, bob); !ok || !acc.canRead || !acc.canWrite {
		t.Fatalf("participant bob should have access, got (%+v, %v)", acc, ok)
	}
	if _, ok := computeDMChannelAccess(auth.RoleAdmin, slug, carol); ok {
		t.Fatal("non-participant admin must not access 1v1 DM channel")
	}
	if _, ok := computeDMChannelAccess(auth.RoleGuest, slug, alice); ok {
		t.Fatal("guest must not access DM channel")
	}
}

func TestValidateDMRequest(t *testing.T) {
	alice := uuid.New()
	bob := uuid.New()

	if err := validateDMRequest(alice, bob, auth.RoleGuest); err == nil {
		t.Fatal("expected guest caller to be rejected")
	}
	if err := validateDMRequest(alice, uuid.Nil, auth.RoleMember); err == nil {
		t.Fatal("expected nil target to be rejected")
	}
	if err := validateDMRequest(alice, alice, auth.RoleMember); err == nil {
		t.Fatal("expected self DM to be rejected")
	}
	if err := validateDMRequest(alice, bob, auth.RoleMember); err != nil {
		t.Fatalf("expected valid DM request, got %v", err)
	}
}
