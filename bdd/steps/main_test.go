package steps

import (
	"fmt"
	"os"
	"testing"

	"github.com/codedone-organization/m-factory/bdd/support"
)

var binDir string

func TestMain(m *testing.M) {
	directory, built, err := support.Binaries()
	if err != nil {
		fmt.Fprintln(os.Stderr, "bdd:", err)
		os.Exit(1)
	}
	binDir = directory
	code := m.Run()
	if built {
		_ = os.RemoveAll(directory)
	}
	os.Exit(code)
}
