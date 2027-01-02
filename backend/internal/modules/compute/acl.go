package compute

import "fmt"

// NodeAccessPredicate returns a SQL boolean expression that mirrors AuthorizeComputeAccess
// for callers that are not workspace owners/admins: the node must have an enabled
// node_workspace_bindings row for the workspace AND the user must hold an explicit
// compute_node_members grant.
//
// wsCol and nodeCol are SQL column expressions (e.g. "j.workspace_id", "j.node_id");
// isManagerParam is a placeholder (e.g. "$3") bound to a bool that is TRUE for workspace
// owners/admins (who bypass the member check); userParam is a placeholder (e.g. "$4")
// bound to the caller's user id.
func NodeAccessPredicate(wsCol, nodeCol, isManagerParam, userParam string) string {
	return fmt.Sprintf(`(%[3]s::boolean OR EXISTS (
		SELECT 1 FROM node_workspace_bindings acl_b
		JOIN compute_node_members acl_m
		  ON acl_m.workspace_id = acl_b.workspace_id AND acl_m.node_id = acl_b.node_id
		WHERE acl_b.workspace_id = %[1]s AND acl_b.node_id = %[2]s
		  AND acl_b.enabled = TRUE AND acl_m.user_id = %[4]s::uuid
	))`, wsCol, nodeCol, isManagerParam, userParam)
}
