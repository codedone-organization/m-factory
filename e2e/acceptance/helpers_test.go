//go:build acceptance

// Package acceptance checks the multi-module split of M-Factory against the
// approved requirements (REQ-SET v4), not against the implementation: module
// layout, the two binaries, the command split, dependency boundaries, test
// preservation, documentation and deployment files, and a full run on the two
// separate binaries.
//
// The tests are black-box. They use the repository only through its files, the
// go tool and the built binaries m-factory and m-runner. Only
// runner_path_test.go links product code (to start the control plane in
// process, as the rest of the e2e module does).
//
// These checks verify the one-time move to the multi-module layout and freeze
// facts of that moment (the 1132 test names of main@60e9da6, the command
// help of the old binary, the wording of CHANGELOG.md), so they are not part
// of go test ./..., just check or CI. Every file carries the acceptance build
// tag. Run them on demand:
//
//	cd e2e && go test -tags acceptance -race -count=1 ./acceptance/...
package acceptance

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	// modulePrefix is the import path of the repository, the parent of its
	// modules.
	modulePrefix = "github.com/codedone-organization/m-factory"
	// versionStamp is injected into both binaries with -X main.version.
	versionStamp = "acceptance-1"
	// goVersion is the Go version of every module (CON-004).
	goVersion = "1.26.6"
)

// productModules are the four modules the product tree moved into (FR-002,
// FR-003).
var productModules = []string{"shared", "controlplane", "runner", "e2e"}

// workspaceModules are every module of go.work: the product's, testkit, the
// code tests share, and bdd, the BDD scenarios.
var workspaceModules = []string{"shared", "controlplane", "runner", "e2e", "testkit", "bdd"}

var (
	rootOnce sync.Once
	rootDir  string
	rootErr  error

	binOnce sync.Once
	binDir  string
	binErr  error
)

// TestMain only removes the binaries built for the run.
func TestMain(m *testing.M) {
	code := m.Run()
	if binDir != "" {
		_ = os.RemoveAll(binDir)
	}
	os.Exit(code)
}

// repoRoot is the directory with go.work: ACCEPT_REPO_ROOT, else the nearest
// parent of the working directory that holds go.work.
func repoRoot(t testing.TB) string {
	t.Helper()
	rootOnce.Do(func() {
		if env := os.Getenv("ACCEPT_REPO_ROOT"); env != "" {
			rootDir = env
			return
		}
		dir, err := os.Getwd()
		if err != nil {
			rootErr = err
			return
		}
		for {
			if _, err := os.Stat(filepath.Join(dir, "go.work")); err == nil {
				rootDir = dir
				return
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				rootErr = errors.New("no go.work above the working directory (set ACCEPT_REPO_ROOT)")
				return
			}
			dir = parent
		}
	})
	if rootErr != nil {
		t.Fatal(rootErr)
	}
	return rootDir
}

func readRepoFile(t testing.TB, rel string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(repoRoot(t), filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(body)
}

func exists(t testing.TB, rel string) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(repoRoot(t), filepath.FromSlash(rel)))
	return err == nil
}

// result is what a finished command left behind.
type result struct {
	code           int
	stdout, stderr string
	timedOut       bool
}

// run executes a command and waits for it. env nil means the test process's
// environment. A command that does not finish within timeout is killed and
// reported as timedOut.
func run(t testing.TB, dir string, env []string, timeout time.Duration, name string, args ...string) result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	command := exec.CommandContext(ctx, name, args...)
	command.Dir = dir
	if env != nil {
		command.Env = env
	}
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	command.WaitDelay = 5 * time.Second
	err := command.Run()
	out := result{stdout: stdout.String(), stderr: stderr.String()}
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		out.timedOut, out.code = true, -1
	case errors.As(err, &exit):
		out.code = exit.ExitCode()
	case err != nil:
		out.code = -1
		out.stderr += "\n" + err.Error()
	}
	return out
}

func (r result) String() string {
	return fmt.Sprintf("code=%d timedOut=%v\nstdout:\n%s\nstderr:\n%s", r.code, r.timedOut, r.stdout, r.stderr)
}

// goTool runs the go command in a module directory (or the root) with the
// ambient environment, so the workspace and module cache are the user's.
func goTool(t testing.TB, dir string, timeout time.Duration, args ...string) result {
	t.Helper()
	return run(t, dir, nil, timeout, "go", args...)
}

// cleanEnv is a minimal environment for running a built binary: nothing of the
// developer's M_FACTORY_*, GITEA_TOKEN and similar leaks in.
func cleanEnv(home string, extra ...string) []string {
	return append([]string{"PATH=/usr/bin:/bin", "HOME=" + home}, extra...)
}

// binaries builds m-factory from ./controlplane and m-runner from ./runner,
// from the repository root, the way the Justfile does (FR-010), once per test
// run. The version is stamped in with -X main.version.
func binaries(t testing.TB) (factory, runner string) {
	t.Helper()
	if dir := os.Getenv("ACCEPT_BIN_DIR"); dir != "" {
		// Debugging aid: use prebuilt m-factory and m-runner from this directory.
		return filepath.Join(dir, "m-factory"), filepath.Join(dir, "m-runner")
	}
	root := repoRoot(t)
	binOnce.Do(func() {
		dir, err := os.MkdirTemp("", "m-factory-acceptance-bin-")
		if err != nil {
			binErr = err
			return
		}
		binDir = dir
		for _, build := range []struct{ out, pkg string }{{"m-factory", "./controlplane"}, {"m-runner", "./runner"}} {
			result := run(t, root, nil, 10*time.Minute, "go", "build", "-trimpath", "-ldflags", "-X main.version="+versionStamp, "-o", filepath.Join(dir, build.out), build.pkg)
			if result.code != 0 {
				binErr = fmt.Errorf("go build %s: %s", build.pkg, result)
				return
			}
		}
	})
	if binErr != nil {
		t.Fatal(binErr)
	}
	return filepath.Join(binDir, "m-factory"), filepath.Join(binDir, "m-runner")
}

// repoFiles lists the files git knows (tracked and not ignored untracked ones)
// that still exist, as slash-separated paths relative to the root.
func repoFiles(t testing.TB) []string {
	t.Helper()
	root := repoRoot(t)
	out := run(t, root, nil, time.Minute, "git", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if out.code != 0 {
		t.Fatalf("git ls-files: %s", out)
	}
	var files []string
	for _, name := range strings.Split(out.stdout, "\x00") {
		if name == "" {
			continue
		}
		if info, err := os.Stat(filepath.Join(root, filepath.FromSlash(name))); err == nil && info.Mode().IsRegular() {
			files = append(files, name)
		}
	}
	sort.Strings(files)
	return files
}

// isText reports whether a file looks like text: no NUL byte in the first 8 KiB.
func isText(body []byte) bool {
	if len(body) > 8192 {
		body = body[:8192]
	}
	return !bytes.Contains(body, []byte{0})
}

// goMod is the part of a go.mod or go.work the tests read.
type goMod struct {
	module   string
	goLine   string
	requires map[string]string
	replaces map[string]string
	uses     []string
}

var (
	moduleLine  = regexp.MustCompile(`(?m)^module\s+(\S+)`)
	goLineRe    = regexp.MustCompile(`(?m)^go\s+(\S+)`)
	directiveRe = regexp.MustCompile(`^(require|replace|use)\s*(\()?\s*(.*)$`)
)

// parseGoMod reads a go.mod or go.work file; it handles single-line and block
// directives.
func parseGoMod(t testing.TB, rel string) goMod {
	t.Helper()
	text := readRepoFile(t, rel)
	mod := goMod{requires: map[string]string{}, replaces: map[string]string{}}
	if m := moduleLine.FindStringSubmatch(text); m != nil {
		mod.module = m[1]
	}
	if m := goLineRe.FindStringSubmatch(text); m != nil {
		mod.goLine = m[1]
	}
	block := ""
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if i := strings.Index(line, "//"); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		if line == "" {
			continue
		}
		if block != "" {
			if line == ")" {
				block = ""
				continue
			}
			mod.add(block, line)
			continue
		}
		if m := directiveRe.FindStringSubmatch(line); m != nil {
			if m[2] == "(" {
				block = m[1]
				continue
			}
			mod.add(m[1], m[3])
		}
	}
	return mod
}

func (m *goMod) add(kind, body string) {
	fields := strings.Fields(body)
	switch kind {
	case "require":
		if len(fields) >= 2 {
			m.requires[fields[0]] = fields[1]
		}
	case "replace":
		for i, f := range fields {
			if f == "=>" && i >= 1 && i+1 < len(fields) {
				m.replaces[fields[0]] = fields[i+1]
			}
		}
	case "use":
		if len(fields) >= 1 {
			m.uses = append(m.uses, strings.TrimPrefix(filepath.ToSlash(filepath.Clean(fields[0])), "./"))
		}
	}
}

// under reports whether an import path is the module path or inside it.
func under(path, module string) bool {
	return path == module || strings.HasPrefix(path, module+"/")
}

func setOf(values []string) map[string]bool {
	set := map[string]bool{}
	for _, v := range values {
		set[v] = true
	}
	return set
}

// diffSets returns the values only in want and only in got.
func diffSets(want, got []string) (missing, extra []string) {
	w, g := setOf(want), setOf(got)
	for _, v := range want {
		if !g[v] {
			missing = append(missing, v)
		}
	}
	for _, v := range got {
		if !w[v] {
			extra = append(extra, v)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	return missing, extra
}
