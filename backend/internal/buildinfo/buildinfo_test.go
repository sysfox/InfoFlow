package buildinfo

import (
	"strings"
	"testing"
)

func TestVariant(t *testing.T) {
	if got := Variant(true); got != "embedded" {
		t.Fatalf("Variant(true) = %q, want %q", got, "embedded")
	}
	if got := Variant(false); got != "api" {
		t.Fatalf("Variant(false) = %q, want %q", got, "api")
	}
}

func TestString(t *testing.T) {
	origVer, origCommit, origDate := Version, Commit, BuildDate
	t.Cleanup(func() {
		Version, Commit, BuildDate = origVer, origCommit, origDate
	})

	Version = "1.2.3"
	Commit = "abc1234"
	BuildDate = "2026-12-29T00:00:00Z"

	got := String()
	want := "infoflow 1.2.3 (abc1234, 2026-12-29T00:00:00Z)"
	if got != want {
		t.Fatalf("String() = %q, want %q", got, want)
	}
	if !strings.HasPrefix(got, "infoflow 1.2.3") {
		t.Fatalf("expected smoke-test prefix 'infoflow 1.2.3', got %q", got)
	}
}
