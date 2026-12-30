//go:build acceptance

package acceptance

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// baselineSkips is how many t.Skip, t.Skipf, t.SkipNow and testing.Short()
// lines the _test.go files held on main@60e9da6.
const baselineSkips = 10

// listedTests runs go test -list in a module and returns "name" per test
// function, one entry per package it was declared in.
func listedTests(t *testing.T, module string) []string {
	t.Helper()
	out := goTool(t, filepath.Join(repoRoot(t), module), 15*time.Minute, "test", "-list", ".*", "./...")
	if out.code != 0 {
		t.Fatalf("go test -list in %s: %s", module, out)
	}
	var names, pending []string
	scanner := bufio.NewScanner(strings.NewReader(out.stdout))
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.HasPrefix(line, "ok") && strings.Contains(line, "\t"):
			names = append(names, pending...)
			pending = nil
		case strings.HasPrefix(line, "?"):
			pending = nil
		case strings.HasPrefix(line, "Test"), strings.HasPrefix(line, "Benchmark"), strings.HasPrefix(line, "Fuzz"), strings.HasPrefix(line, "Example"):
			pending = append(pending, strings.TrimSpace(line))
		}
	}
	return names
}

// TC-050 (AC-011, NFR-002): every top-level test function of the old tree
// (go test -list at main@60e9da6) still exists in the new modules. Moves
// between packages are allowed; a name that occurs twice in the old tree must
// occur at least twice. e2e/acceptance itself is not counted as a replacement.
func TestAC011_NoTestFunctionLost(t *testing.T) {
	want := map[string]int{}
	body := readFile(t, filepath.Join("testdata", "baseline-tests.txt"))
	total := 0
	for _, line := range strings.Split(body, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 {
			want[fields[1]]++
			total++
		}
	}
	if total != 1132 {
		t.Fatalf("baseline list has %d entries, want 1132", total)
	}
	got := map[string]int{}
	for _, module := range productModules {
		for _, name := range listedTests(t, module) {
			got[name]++
		}
	}
	var lost []string
	for name, count := range want {
		if got[name] < count {
			lost = append(lost, name+" (baseline "+strconv.Itoa(count)+", now "+strconv.Itoa(got[name])+")")
		}
	}
	sort.Strings(lost)
	if len(lost) > 0 {
		t.Errorf("%d test functions of the old tree are missing from the new modules:\n%s", len(lost), strings.Join(lost, "\n"))
	}
	sum := 0
	for _, count := range got {
		sum += count
	}
	t.Logf("tests listed: %d now (including new ones), %d on the baseline", sum, total)
}

// TC-051 (NFR-002): the move did not add skips. This is a necessary condition,
// not proof that no assertion was weakened; that is reviewed by diff.
func TestNFR002_NoNewSkips(t *testing.T) {
	skip := regexp.MustCompile(`t\.Skip(f|Now)?\(|testing\.Short\(\)`)
	count := 0
	var where []string
	for _, name := range repoFiles(t) {
		if !strings.HasSuffix(name, "_test.go") || strings.HasPrefix(name, "e2e/acceptance/") {
			continue
		}
		file, err := os.Open(filepath.Join(repoRoot(t), filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		scanner := bufio.NewScanner(file)
		scanner.Buffer(make([]byte, 1<<20), 1<<20)
		for number := 1; scanner.Scan(); number++ {
			if skip.MatchString(scanner.Text()) {
				count++
				where = append(where, name+":"+strconv.Itoa(number))
			}
		}
		_ = file.Close()
	}
	if count > baselineSkips {
		t.Errorf("%d skip lines in _test.go files, the baseline had %d:\n%s", count, baselineSkips, strings.Join(where, "\n"))
	}
}

// TC-052 (AC-010, NFR-004): in every module go build, go vet and gofmt are
// clean and go mod tidy would not change anything. staticcheck, test -race and
// the Python and npm checks are part of just check, which the tester runs
// separately.
func TestAC010_ModuleHealth(t *testing.T) {
	root := repoRoot(t)
	for _, module := range workspaceModules {
		dir := filepath.Join(root, module)
		t.Run(module, func(t *testing.T) {
			if out := goTool(t, dir, 15*time.Minute, "build", "./..."); out.code != 0 {
				t.Errorf("go build ./...: %s", out)
			}
			if out := goTool(t, dir, 15*time.Minute, "vet", "./..."); out.code != 0 {
				t.Errorf("go vet ./...: %s", out)
			}
			if out := run(t, dir, nil, time.Minute, "gofmt", "-l", "."); out.code != 0 || strings.TrimSpace(out.stdout) != "" {
				t.Errorf("gofmt -l reports unformatted files:\n%s", out)
			}
			if out := goTool(t, dir, 10*time.Minute, "mod", "tidy", "-diff"); out.code != 0 {
				t.Errorf("go mod tidy would change the module: %s", out)
			}
		})
	}
}
