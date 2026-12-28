// Package boundaries checks the dependency rules between M-Factory's Go
// modules: shared depends on none of the others, and the control plane and
// the runner depend only on shared, never on each other or on e2e.
package boundaries

import (
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const modulePrefix = "github.com/codedone-organization/m-factory/"

// forbidden names, for each product module, the modules it must not depend on.
// e2e is not a product module: it may depend on all of them.
var forbidden = map[string][]string{
	"shared":       {"controlplane", "runner", "e2e"},
	"controlplane": {"runner", "e2e"},
	"runner":       {"controlplane", "e2e"},
}

var projectPath = regexp.MustCompile(`^` + regexp.QuoteMeta(modulePrefix) + `(controlplane|runner|e2e)(/|$)`)

// violations returns the package or module paths in paths that module must not
// depend on, in order. A path may carry a suffix such as " [pkg.test]".
func violations(module string, paths []string) []string {
	var found []string
	for _, path := range paths {
		match := projectPath.FindStringSubmatch(path)
		if match != nil && slices.Contains(forbidden[module], match[1]) {
			found = append(found, path)
		}
	}
	return found
}

func TestViolationsFindForbiddenDependencies(t *testing.T) {
	for _, test := range []struct {
		module string
		paths  []string
		want   []string
	}{
		{"shared", []string{modulePrefix + "shared/forge", "go.yaml.in/yaml/v3"}, nil},
		{"shared", []string{modulePrefix + "controlplane/server", modulePrefix + "runner", modulePrefix + "e2e/examples"}, []string{modulePrefix + "controlplane/server", modulePrefix + "runner", modulePrefix + "e2e/examples"}},
		{"controlplane", []string{modulePrefix + "controlplane/engine", modulePrefix + "shared/protocol"}, nil},
		{"controlplane", []string{modulePrefix + "runner/config [" + modulePrefix + "controlplane/internal/cli.test]"}, []string{modulePrefix + "runner/config [" + modulePrefix + "controlplane/internal/cli.test]"}},
		{"controlplane", []string{modulePrefix + "e2e"}, []string{modulePrefix + "e2e"}},
		{"runner", []string{modulePrefix + "runner/agentrunner", modulePrefix + "shared/harness"}, nil},
		{"runner", []string{modulePrefix + "controlplane/tickets", modulePrefix + "e2e/enginerun"}, []string{modulePrefix + "controlplane/tickets", modulePrefix + "e2e/enginerun"}},
		// Only whole path segments count: a sibling with a longer name is not the module.
		{"runner", []string{modulePrefix + "controlplanes", modulePrefix + "e2etools"}, nil},
	} {
		if got := violations(test.module, test.paths); !slices.Equal(got, test.want) {
			t.Errorf("violations(%s, %v) = %v, want %v", test.module, test.paths, got, test.want)
		}
	}
}

// workspaceRoot is the nearest directory above the test that holds go.work.
func workspaceRoot(t *testing.T) string {
	t.Helper()
	start, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	for directory := start; ; directory = filepath.Dir(directory) {
		if _, err := os.Stat(filepath.Join(directory, "go.work")); err == nil {
			return directory
		}
		if filepath.Dir(directory) == directory {
			t.Fatalf("no go.work above %s", start)
		}
	}
}

func goCommand(t *testing.T, directory string, args ...string) []byte {
	t.Helper()
	command := exec.Command("go", args...)
	command.Dir = directory
	output, err := command.Output()
	if err != nil {
		stderr := ""
		if exit, ok := err.(*exec.ExitError); ok {
			stderr = string(exit.Stderr)
		}
		t.Fatalf("go %s in %s: %v\n%s", strings.Join(args, " "), directory, err, stderr)
	}
	return output
}

func TestModulesDependOnlyOnWhatTheyMay(t *testing.T) {
	root := workspaceRoot(t)
	for module := range forbidden {
		t.Run(module, func(t *testing.T) {
			directory := filepath.Join(root, module)
			packages := strings.Split(strings.TrimSpace(string(goCommand(t, directory, "list", "-deps", "-test", "./..."))), "\n")
			if !slices.ContainsFunc(packages, func(path string) bool { return strings.HasPrefix(path, modulePrefix+module) }) {
				t.Fatalf("go list found none of %s's packages in %s", module, directory)
			}
			if found := violations(module, packages); len(found) > 0 {
				t.Errorf("%s depends on %v", module, found)
			}

			var goMod struct {
				Module  struct{ Path string }
				Require []struct{ Path string }
			}
			if err := json.Unmarshal(goCommand(t, directory, "mod", "edit", "-json"), &goMod); err != nil {
				t.Fatalf("parse %s/go.mod: %v", module, err)
			}
			if goMod.Module.Path != modulePrefix+module {
				t.Fatalf("%s/go.mod declares module %s", module, goMod.Module.Path)
			}
			var required []string
			for _, requirement := range goMod.Require {
				required = append(required, requirement.Path)
			}
			if found := violations(module, required); len(found) > 0 {
				t.Errorf("%s/go.mod requires %v", module, found)
			}
		})
	}
}

func TestSharedHasNoInternalPackages(t *testing.T) {
	shared := filepath.Join(workspaceRoot(t), "shared")
	err := filepath.WalkDir(shared, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && entry.Name() == "internal" {
			t.Errorf("%s: shared code must not be internal", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
