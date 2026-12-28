//go:build darwin || linux

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var builtBinary string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "m-runner-bin-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "create temp dir: %v\n", err)
		os.Exit(1)
	}
	builtBinary = filepath.Join(dir, "m-runner")
	if output, err := exec.Command("go", "build", "-o", builtBinary, ".").CombinedOutput(); err != nil {
		_ = os.RemoveAll(dir)
		fmt.Fprintf(os.Stderr, "build m-runner: %v: %s\n", err, output)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func TestBinaryPrintsVersion(t *testing.T) {
	output, err := exec.Command(builtBinary, "version").CombinedOutput()
	if err != nil {
		t.Fatalf("version: %v: %s", err, output)
	}
	if strings.TrimSpace(string(output)) != "dev" {
		t.Fatalf("version = %q", output)
	}
}
