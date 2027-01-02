package pageext

import (
	"slices"
	"testing"
)

func TestExtractMarkdownRefsHyphenatedIdent(t *testing.T) {
	_, _, idents := extractMarkdownRefs("See FE-CORE-42 and feature/fix-FE-CORE-7 and PROJ-9.")
	want := []string{"FE-CORE-42", "CORE-42", "fix-FE-CORE-7", "FE-CORE-7", "CORE-7", "PROJ-9"}
	if !slices.Equal(idents, want) {
		t.Fatalf("idents = %v, want %v", idents, want)
	}
}
