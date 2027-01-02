package compute

import (
	"strings"
	"testing"
)

func TestNodeAccessPredicateRequiresBindingAndMember(t *testing.T) {
	got := NodeAccessPredicate("j.workspace_id", "j.node_id", "$3", "$4")
	for _, want := range []string{
		"$3::boolean OR EXISTS",
		"node_workspace_bindings",
		"compute_node_members",
		"acl_b.workspace_id = j.workspace_id",
		"acl_b.node_id = j.node_id",
		"acl_b.enabled = TRUE",
		"acl_m.user_id = $4::uuid",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("predicate missing %q:\n%s", want, got)
		}
	}
}
