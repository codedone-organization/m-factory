// Package support prepares the binaries used by the BDD scenarios.
package support

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// binariesEnv names a directory holding m-factory and m-runner built
// beforehand. Without it, TestMain builds both from ../controlplane and
// ../runner.
const binariesEnv = "M_FACTORY_IT_BIN"

// Binaries returns the directory with m-factory and m-runner, and whether it
// built them into a temporary directory the caller removes.
func Binaries() (string, bool, error) {
	if prebuilt := os.Getenv(binariesEnv); prebuilt != "" {
		directory, err := filepath.Abs(prebuilt)
		if err != nil {
			return "", false, fmt.Errorf("%s=%s: %w", binariesEnv, prebuilt, err)
		}
		for _, name := range []string{"m-factory", "m-runner"} {
			if info, err := os.Stat(filepath.Join(directory, name)); err != nil || info.IsDir() {
				return "", false, fmt.Errorf("%s=%s has no %s binary", binariesEnv, prebuilt, name)
			}
		}
		fmt.Fprintln(os.Stderr, "bdd: using prebuilt binaries from "+directory)
		return directory, false, nil
	}
	fmt.Fprintln(os.Stderr, "bdd: building m-factory and m-runner")
	directory, err := os.MkdirTemp("", "m-factory-bdd-")
	if err != nil {
		return "", false, err
	}
	for name, source := range map[string]string{"m-factory": "../../controlplane", "m-runner": "../../runner"} {
		build := exec.Command("go", "build", "-o", filepath.Join(directory, name), ".")
		build.Dir = source
		build.Stdout, build.Stderr = os.Stderr, os.Stderr
		if err := build.Run(); err != nil {
			_ = os.RemoveAll(directory)
			return "", false, errors.New("build " + name + ": " + err.Error())
		}
	}
	return directory, true, nil
}
