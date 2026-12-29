package buildinfo

import "fmt"

// Build-time metadata overridden via:
//   -ldflags "-X github.com/infoflow/infoflow/backend/internal/buildinfo.Version=X.Y.Z ..."
var (
	Version   = "0.3.1"
	Commit    = "dev"
	BuildDate = "unknown"
)

// Variant returns the binary flavor ("embedded" or "api").
func Variant(embedded bool) string {
	if embedded {
		return "embedded"
	}
	return "api"
}

// String returns the human-readable version banner used by CLI and smoke tests.
func String() string {
	return fmt.Sprintf("infoflow %s (%s, %s)", Version, Commit, BuildDate)
}
