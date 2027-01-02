package channel

import (
	"strings"
	"testing"
)

func TestBuildMessageSearchClause(t *testing.T) {
	clause, args := buildMessageSearchClause("   ", 5)
	if clause != "" || len(args) != 0 {
		t.Fatalf("blank query should yield empty clause, got %q %v", clause, args)
	}

	clause, args = buildMessageSearchClause(`deploy 100%_ok\v2 DEPLOY`, 5)
	if !strings.Contains(clause, `m.body ILIKE $5 ESCAPE '\'`) || !strings.Contains(clause, `m.body ILIKE $6 ESCAPE '\'`) {
		t.Fatalf("unexpected clause: %s", clause)
	}
	if len(args) != 2 {
		t.Fatalf("expected 2 deduplicated args, got %d (%v)", len(args), args)
	}
	if args[0] != "%deploy%" || args[1] != `%100\%\_ok\\v2%` {
		t.Fatalf("unexpected args: %v", args)
	}

	// Token cap at 8
	_, args = buildMessageSearchClause("a b c d e f g h i j", 1)
	if len(args) != 8 {
		t.Fatalf("expected 8 capped args, got %d", len(args))
	}
}
