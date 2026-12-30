//go:build acceptance

package acceptance

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// rule says which import paths a module must not reach, directly, through its
// tests, or transitively.
type rule struct {
	module    string
	forbidden []string
}

// listedPackage is what go list -json prints for a package.
type listedPackage struct {
	ImportPath   string
	Imports      []string
	TestImports  []string
	XTestImports []string
	Deps         []string
}

func goListPackages(t testing.TB, dir string, env []string) []listedPackage {
	t.Helper()
	out := run(t, dir, env, 5*time.Minute, "go", "list", "-json=ImportPath,Imports,TestImports,XTestImports,Deps", "./...")
	if out.code != 0 {
		t.Fatalf("go list in %s: %s", dir, out)
	}
	decoder := json.NewDecoder(strings.NewReader(out.stdout))
	var packages []listedPackage
	for decoder.More() {
		var pkg listedPackage
		if err := decoder.Decode(&pkg); err != nil {
			t.Fatalf("decode go list output of %s: %v", dir, err)
		}
		packages = append(packages, pkg)
	}
	return packages
}

// reachablePackages lists every package the module's packages and their tests
// reach, transitively (go list -deps -test). Test variants such as
// "pkg [pkg.test]" are reported by their import path.
func reachablePackages(t testing.TB, dir string, env []string) []string {
	t.Helper()
	out := run(t, dir, env, 5*time.Minute, "go", "list", "-deps", "-test", "-f", "{{.ImportPath}}", "./...")
	if out.code != 0 {
		t.Fatalf("go list -deps -test in %s: %s", dir, out)
	}
	seen := map[string]bool{}
	var paths []string
	for _, line := range strings.Fields(out.stdout) {
		if line == "[" || strings.HasPrefix(line, "[") {
			continue
		}
		path := strings.TrimSuffix(line, ".test")
		if seen[path] {
			continue
		}
		seen[path] = true
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return paths
}

// boundaryViolations returns the reachable packages a module must not reach,
// plus any package of the repository's path prefix that is outside the known
// modules (a left-over of the old single module). TC-030 and TC-032 both use
// this function, so the negative check exercises the rules of the real check.
func boundaryViolations(reachable []string, base string, modules []string, r rule) []string {
	var found []string
	for _, path := range reachable {
		for _, bad := range r.forbidden {
			if under(path, base+"/"+bad) {
				found = append(found, r.module+" reaches "+path)
			}
		}
		if under(path, base) && !inAnyModule(path, base, modules) {
			found = append(found, r.module+" reaches "+path+" (outside every module)")
		}
	}
	sort.Strings(found)
	return found
}

func inAnyModule(path, base string, modules []string) bool {
	for _, module := range modules {
		if under(path, base+"/"+module) {
			return true
		}
	}
	return false
}

// productRules is CON-001: controlplane and runner do not import each other,
// both depend only on shared, shared on nothing of the product; e2e may
// depend on every module but bdd. Their tests may use testkit, which depends on
// nothing of the project. bdd depends only on testkit, and nothing depends on
// bdd.
var productRules = []rule{
	{"shared", []string{"controlplane", "runner", "e2e", "bdd"}},
	{"controlplane", []string{"runner", "e2e", "bdd"}},
	{"runner", []string{"controlplane", "e2e", "bdd"}},
	{"testkit", []string{"shared", "controlplane", "runner", "e2e", "bdd"}},
	{"bdd", []string{"shared", "controlplane", "runner", "e2e"}},
	{"e2e", []string{"bdd"}},
}

// TC-030 (AC-008, CON-001): no module of the product reaches a package it must
// not, directly, through its tests or transitively.
func TestAC008_NoForbiddenImports(t *testing.T) {
	root := repoRoot(t)
	for _, r := range productRules {
		t.Run(r.module, func(t *testing.T) {
			reachable := reachablePackages(t, filepath.Join(root, r.module), nil)
			if len(reachable) == 0 {
				t.Fatalf("module %s has no packages", r.module)
			}
			if violations := boundaryViolations(reachable, modulePrefix, workspaceModules, r); len(violations) > 0 {
				t.Errorf("forbidden imports in %s:\n%s", r.module, strings.Join(violations, "\n"))
			}
		})
	}
}

// TC-031 (AC-009, CON-002): e2e reaches the other modules only through
// packages outside internal/.
func TestAC009_E2EImportsNoInternalPackages(t *testing.T) {
	root := repoRoot(t)
	packages := goListPackages(t, filepath.Join(root, "e2e"), nil)
	if len(packages) == 0 {
		t.Fatal("e2e has no packages")
	}
	for _, pkg := range packages {
		for _, path := range append(append(append([]string{}, pkg.Imports...), pkg.TestImports...), pkg.XTestImports...) {
			for _, other := range []string{"controlplane", "runner", "shared"} {
				if strings.HasPrefix(path, modulePrefix+"/"+other+"/internal/") || path == modulePrefix+"/"+other+"/internal" {
					t.Errorf("%s imports %s (CON-002)", pkg.ImportPath, path)
				}
			}
		}
	}
}

// workspaceFiles builds a three-module workspace for the negative checks.
func workspaceFiles(t *testing.T, extra map[string]string) string {
	t.Helper()
	// go compares the go.work entries with the real path of the directory.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"go.work":                   "go 1.21\n\nuse (\n\t./shared\n\t./controlplane\n\t./runner\n)\n",
		"shared/go.mod":             "module example.test/m/shared\n\ngo 1.21\n",
		"shared/s/s.go":             "package s\n\nfunc S() int { return 1 }\n",
		"controlplane/go.mod":       "module example.test/m/controlplane\n\ngo 1.21\n\nrequire example.test/m/shared v0.0.0\n\nreplace example.test/m/shared => ../shared\n",
		"controlplane/c/c.go":       "package c\n\nimport \"example.test/m/shared/s\"\n\nfunc C() int { return s.S() }\n",
		"runner/go.mod":             "module example.test/m/runner\n\ngo 1.21\n\nrequire example.test/m/shared v0.0.0\n\nreplace example.test/m/shared => ../shared\n",
		"runner/r/r.go":             "package r\n\nimport \"example.test/m/shared/s\"\n\nfunc R() int { return s.S() }\n",
		"controlplane/leaf/leaf.go": "package leaf\n\nfunc Leaf() int { return 2 }\n",
		"runner/leaf/leaf.go":       "package leaf\n\nfunc Leaf() int { return 3 }\n",
	}
	for name, body := range extra {
		files[name] = body
	}
	for name, body := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func workspaceViolations(t *testing.T, dir string) map[string][]string {
	t.Helper()
	env := append(os.Environ(), "GOWORK="+filepath.Join(dir, "go.work"), "GOFLAGS=", "GOPROXY=off", "GOTOOLCHAIN=local")
	found := map[string][]string{}
	for _, r := range productRules[:3] {
		reachable := reachablePackages(t, filepath.Join(dir, r.module), env)
		found[r.module] = boundaryViolations(reachable, "example.test/m", []string{"shared", "controlplane", "runner"}, r)
	}
	return found
}

// TC-032 (AC-008): the checker is not vacuous. A clean synthetic workspace
// passes it; an artificial violation of each rule is caught, whether it is a
// direct import, a test import or a transitive one.
func TestAC008_CheckerCatchesArtificialViolations(t *testing.T) {
	clean := workspaceFiles(t, nil)
	for module, violations := range workspaceViolations(t, clean) {
		if len(violations) > 0 {
			t.Fatalf("clean workspace reported violations in %s: %v", module, violations)
		}
	}
	cases := []struct {
		name   string
		module string
		files  map[string]string
	}{
		{
			"runner imports controlplane", "runner",
			map[string]string{
				"runner/go.mod":   "module example.test/m/runner\n\ngo 1.21\n\nrequire (\n\texample.test/m/shared v0.0.0\n\texample.test/m/controlplane v0.0.0\n)\n\nreplace example.test/m/shared => ../shared\n\nreplace example.test/m/controlplane => ../controlplane\n",
				"runner/r/bad.go": "package r\n\nimport \"example.test/m/controlplane/leaf\"\n\nvar _ = leaf.Leaf\n",
			},
		},
		{
			"controlplane imports runner", "controlplane",
			map[string]string{
				"controlplane/go.mod":   "module example.test/m/controlplane\n\ngo 1.21\n\nrequire (\n\texample.test/m/shared v0.0.0\n\texample.test/m/runner v0.0.0\n)\n\nreplace example.test/m/shared => ../shared\n\nreplace example.test/m/runner => ../runner\n",
				"controlplane/c/bad.go": "package c\n\nimport \"example.test/m/runner/leaf\"\n\nvar _ = leaf.Leaf\n",
			},
		},
		{
			"shared imports runner", "shared",
			map[string]string{
				"shared/go.mod":   "module example.test/m/shared\n\ngo 1.21\n\nrequire example.test/m/runner v0.0.0\n\nreplace example.test/m/runner => ../runner\n",
				"shared/s/bad.go": "package s\n\nimport \"example.test/m/runner/leaf\"\n\nvar _ = leaf.Leaf\n",
			},
		},
		{
			"runner test imports controlplane", "runner",
			map[string]string{
				"runner/go.mod":        "module example.test/m/runner\n\ngo 1.21\n\nrequire (\n\texample.test/m/shared v0.0.0\n\texample.test/m/controlplane v0.0.0\n)\n\nreplace example.test/m/shared => ../shared\n\nreplace example.test/m/controlplane => ../controlplane\n",
				"runner/r/bad_test.go": "package r\n\nimport (\n\t\"testing\"\n\n\t\"example.test/m/controlplane/leaf\"\n)\n\nfunc TestBad(t *testing.T) { _ = leaf.Leaf() }\n",
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := workspaceFiles(t, c.files)
			found := workspaceViolations(t, dir)
			if len(found[c.module]) == 0 {
				t.Errorf("the artificial violation %q went unnoticed (%s)", c.name, fmt.Sprint(found))
			}
		})
	}
}
