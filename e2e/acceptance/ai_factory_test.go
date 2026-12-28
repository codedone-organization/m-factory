//go:build acceptance

package acceptance

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TC-080 (AC-018, FR-016): the AI-factory template moved from templates/ to
// controlplane/templates/ai-factory (by way of controlplane/examples) with its
// content unchanged, and the root
// templates/ is gone. The reference is the manifest of templates/ai-factory as
// it stood in the tree right before the move (testdata/baseline-ai-factory-manifest.txt,
// sha256 per file, executable bit). That tree already carried the m-factory to m-runner command
// renames of FR-008, which is why it is not compared with HEAD: HEAD still has
// the old command lines in these files.
func TestAC018_AIFactoryMovedUnchanged(t *testing.T) {
	if exists(t, "templates") {
		t.Error("the root templates/ must not exist (FR-016)")
	}
	want := map[string]string{}
	for _, line := range strings.Split(readFile(t, filepath.Join("testdata", "baseline-ai-factory-manifest.txt")), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		rel, ok := strings.CutPrefix(fields[1], "templates/ai-factory/")
		if !ok {
			t.Fatalf("unexpected manifest path %q", fields[1])
		}
		want[rel] = fields[0]
	}
	if len(want) != 31 {
		t.Fatalf("manifest has %d files, want 31", len(want))
	}
	root := filepath.Join(repoRoot(t), "controlplane", "templates", "ai-factory")
	got := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		sum := sha256.Sum256(body)
		got[filepath.ToSlash(rel)] = hex.EncodeToString(sum[:])
		return nil
	})
	if err != nil {
		t.Fatalf("controlplane/templates/ai-factory: %v", err)
	}
	var problems []string
	for rel, hash := range want {
		switch have, ok := got[rel]; {
		case !ok:
			problems = append(problems, "missing: "+rel)
		case have != hash:
			problems = append(problems, "content changed: "+rel)
		}
	}
	for rel := range got {
		if _, ok := want[rel]; !ok {
			problems = append(problems, "unexpected file: "+rel)
		}
	}
	sort.Strings(problems)
	if len(problems) > 0 {
		t.Errorf("controlplane/templates/ai-factory differs from the template as it was (%d):\n%s", len(problems), strings.Join(problems, "\n"))
	}
	// Only the executable bit is compared: the other permission bits of a
	// working copy depend on the checkout (git records just this one).
	for _, line := range strings.Split(readFile(t, filepath.Join("testdata", "baseline-ai-factory-modes.txt")), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		wantMode, err := strconv.ParseUint(fields[0], 8, 32)
		if err != nil {
			t.Fatal(err)
		}
		rel := strings.TrimPrefix(fields[1], "templates/ai-factory/")
		info, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			continue // reported as missing above
		}
		if got, was := info.Mode().Perm()&0o111 != 0, wantMode&0o111 != 0; got != was {
			t.Errorf("%s: executable = %v, was %v", rel, got, was)
		}
	}
	for _, rel := range []string{"controlplane/templates/ai-factory/runner.yaml", "controlplane/templates/ai-factory/factory/factory.yaml"} {
		if !exists(t, rel) {
			t.Errorf("%s is missing", rel)
		}
	}
}

// TC-081 (AC-019, FR-017): the template is not embedded into the binary. The
// //go:embed line of controlplane/templates/assets.go is the one of
// main@60e9da6, and the embedded file set holds nothing of ai-factory.
func TestAC019_AIFactoryIsNotEmbedded(t *testing.T) {
	var want []string
	for _, line := range strings.Split(readFile(t, filepath.Join("testdata", "baseline-embed.txt")), "\n") {
		if strings.TrimSpace(line) != "" {
			want = append(want, strings.TrimSpace(line))
		}
	}
	var got []string
	for _, line := range strings.Split(readRepoFile(t, "controlplane/templates/assets.go"), "\n") {
		if strings.Contains(line, "go:embed") {
			got = append(got, strings.TrimSpace(line))
		}
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("//go:embed lines changed: got %q, want %q", got, want)
	}
	out := goTool(t, filepath.Join(repoRoot(t), "controlplane"), 5*time.Minute, "list", "-f", `{{join .EmbedFiles "\n"}}`, "./templates")
	if out.code != 0 {
		t.Fatalf("go list ./templates: %s", out)
	}
	embedded := strings.Fields(out.stdout)
	if len(embedded) == 0 {
		t.Fatal("no embedded files listed for controlplane/templates")
	}
	for _, name := range embedded {
		if strings.HasPrefix(name, "ai-factory/") || strings.Contains(name, "ai-factory") {
			t.Errorf("the embedded files include %s", name)
		}
	}
}

// pythonTestIDs lists the unittest ids found in scripts/ without running them.
func pythonTestIDs(t *testing.T) []string {
	t.Helper()
	script := `import unittest
def walk(s):
    for t in s:
        if isinstance(t, unittest.TestSuite):
            yield from walk(t)
        else:
            yield t.id()
for i in sorted(walk(unittest.defaultTestLoader.discover('scripts', pattern='test_*.py'))):
    print(i)
`
	out := run(t, repoRoot(t), nil, 2*time.Minute, "python3", "-c", script)
	if out.code != 0 {
		t.Fatalf("listing the Python tests: %s", out)
	}
	return strings.Fields(out.stdout)
}

// TC-082 (AC-020, AC-022, FR-018): the scripts use the new template path and
// keep their tests: nothing in scripts/ points to the root templates/,
// setup-ai-factory.py
// names controlplane/templates/ai-factory, every Python test of the baseline
// (22) still exists, and they all pass.
func TestAC020_ScriptsUseTheNewPathAndKeepTheirTests(t *testing.T) {
	scripts := filepath.Join(repoRoot(t), "scripts")
	var hits []string
	err := filepath.WalkDir(scripts, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == "__pycache__" {
				return fs.SkipDir
			}
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil || !isText(body) {
			return err
		}
		for number, line := range strings.Split(string(body), "\n") {
			if rootTemplates.MatchString(line) {
				rel, _ := filepath.Rel(repoRoot(t), path)
				hits = append(hits, rel+":"+strconv.Itoa(number+1)+": "+strings.TrimSpace(line))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	report(t, "references to the root templates/ in scripts/", hits)
	if !strings.Contains(readRepoFile(t, "scripts/setup-ai-factory.py"), "controlplane/templates/ai-factory") {
		t.Error("scripts/setup-ai-factory.py does not name controlplane/templates/ai-factory")
	}

	have := setOf(pythonTestIDs(t))
	var lost []string
	for _, id := range strings.Fields(readFile(t, filepath.Join("testdata", "baseline-python-tests.txt"))) {
		if !have[id] {
			lost = append(lost, id)
		}
	}
	if len(lost) > 0 {
		t.Errorf("Python tests of the baseline are missing now:\n%s", strings.Join(lost, "\n"))
	}

	out := run(t, repoRoot(t), nil, 10*time.Minute, "python3", "-m", "unittest", "discover", "-s", "scripts", "-p", "test_*.py")
	if out.code != 0 {
		t.Errorf("python3 -m unittest discover -s scripts failed: %s", out)
	}
	if !regexp.MustCompile(`Ran \d+ tests`).MatchString(out.stderr + out.stdout) {
		t.Errorf("the Python run did not report its tests: %s", out)
	}
}
