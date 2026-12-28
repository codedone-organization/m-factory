package runner

import (
	"context"
	"os"
	"testing"

	"github.com/codedone-organization/m-factory/shared/protocol"
)

// TestMain turns the branch-protection check off, because most tests run steps
// against a local Git remote with no Gitea behind it. boundary_test.go checks
// it against a fake Gitea.
func TestMain(m *testing.M) {
	boundaryCheck = func(context.Context, protocol.RunRequest, []string) error { return nil }
	os.Exit(m.Run())
}
