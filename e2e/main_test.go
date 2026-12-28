package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// mFactoryBin holds m-factory and m-runner built from this tree, first on PATH
// for every test, so a step that calls m-runner agent-log runs the real
// command.
var mFactoryBin string

func TestMain(m *testing.M) {
	directory, err := os.MkdirTemp("", "m-factory-e2e-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	for name, pkg := range map[string]string{
		"m-factory": "github.com/codedone-organization/m-factory/controlplane",
		"m-runner":  "github.com/codedone-organization/m-factory/runner",
	} {
		build := exec.Command("go", "build", "-o", filepath.Join(directory, name), pkg)
		build.Stdout, build.Stderr = os.Stderr, os.Stderr
		if err := build.Run(); err != nil {
			fmt.Fprintln(os.Stderr, "build "+name+":", err)
			_ = os.RemoveAll(directory)
			os.Exit(1)
		}
	}
	mFactoryBin = directory
	code := m.Run()
	_ = os.RemoveAll(directory)
	os.Exit(code)
}
