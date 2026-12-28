//go:build acceptance

package acceptance

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// runnerSide are the first words of baseline commands that moved to m-runner
// (FR-005); "runner" itself moves with its subcommands to the top level.
var runnerSide = map[string]bool{
	"runner": true, "agent": true, "agent-log": true, "push": true, "pr": true, "merge": true,
	"verdict": true, "gate": true, "kubernetes": true, "sandbox": true,
}

// configFlagLine is the description of the global --config flag, which names
// the default file of the program. Which default the split programs state is
// not specified (only the program name may change), so the line is compared
// only as "a --config flag exists".
var configFlagLine = regexp.MustCompile(`(?m)^(\s+--config string\s+).*$`)

// canonicalHelp makes a baseline help (from the m-factory of main@60e9da6)
// and the help of the new program comparable: only the program name differs.
func canonicalHelp(text string, fromRunner bool, baseline bool) string {
	if baseline {
		text = strings.ReplaceAll(text, "m-factory runner ", "m-factory ")
	} else if fromRunner {
		text = strings.ReplaceAll(text, "m-runner", "m-factory")
	}
	return configFlagLine.ReplaceAllString(text, "${1}<config flag>")
}

// TC-020 (FR-005, AC-003): every command's --help matches the baseline help
// except for the program name (flags, usage, descriptions of the commands that
// were moved or kept).
func TestFR005_HelpMatchesBaseline(t *testing.T) {
	factory, runner := binaries(t)
	home := scratchDir(t)
	files, err := filepath.Glob(filepath.Join("testdata", "baseline-help", "*.txt"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no baseline help files: %v", err)
	}
	sort.Strings(files)
	for _, file := range files {
		key := strings.TrimSuffix(filepath.Base(file), ".txt")
		if key == "ROOT" || key == "runner" {
			continue // roots are checked as command lists in TC-012 and TC-013
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		text := strings.TrimRight(string(raw), "\n")
		cut := strings.LastIndex(text, "\nexit=")
		if cut < 0 || text[cut+len("\nexit="):] != "0" {
			t.Fatalf("%s: baseline help did not exit 0", file)
		}
		text = text[:cut] + "\n"
		args := strings.Split(key, "__")
		binary, fromRunner := factory, false
		if args[0] == "runner" {
			args, binary, fromRunner = args[1:], runner, true
		} else if runnerSide[args[0]] {
			binary, fromRunner = runner, true
		}
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			out := run(t, home, cleanEnv(home), time.Minute, binary, append(append([]string{}, args...), "--help")...)
			if out.code != 0 {
				t.Fatalf("--help exit %d: %s", out.code, out)
			}
			want, got := canonicalHelp(text, fromRunner, true), canonicalHelp(out.stdout, fromRunner, false)
			if args[0] == "version" {
				// The description of version names the program; the rest
				// (usage, flags) must match.
				want, got = dropFirstLine(want), dropFirstLine(got)
			}
			if want != got {
				t.Errorf("help differs from the baseline (program name aside)\n--- baseline\n%s\n--- got\n%s", want, got)
			}
		})
	}
}

func dropFirstLine(text string) string {
	if i := strings.Index(text, "\n"); i >= 0 {
		return text[i+1:]
	}
	return text
}

// TC-021 (FR-005): exit codes, stdout and stderr of failing and degenerate
// invocations match the baseline except for the program name. testdata holds
// what main@60e9da6 printed for each case.
func TestFR005_ExitCodesAndOutputMatchBaseline(t *testing.T) {
	factory, runner := binaries(t)
	files, err := filepath.Glob(filepath.Join("testdata", "cli-golden", "*.args"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no golden cases: %v", err)
	}
	sort.Strings(files)
	for _, file := range files {
		name := strings.TrimSuffix(filepath.Base(file), ".args")
		if name == "version" {
			continue // the stamped version is checked in TC-010
		}
		argsText := readFile(t, file)
		fields := strings.Fields(argsText)
		wantCode, err := strconv.Atoi(strings.TrimSpace(readFile(t, filepath.Join("testdata", "cli-golden", name+".code"))))
		if err != nil {
			t.Fatal(err)
		}
		wantOut := readFile(t, filepath.Join("testdata", "cli-golden", name+".stdout"))
		wantErr := readFile(t, filepath.Join("testdata", "cli-golden", name+".stderr"))
		// Commands that exist on both programs are tried on both.
		type target struct {
			binary string
			args   []string
			runner bool
		}
		var targets []target
		switch {
		case fields[0] == "runner":
			targets = append(targets, target{runner, fields[1:], true})
		case runnerSide[fields[0]]:
			targets = append(targets, target{runner, fields, true})
		case name == "unknown-command" || name == "unknown-flag" || name == "version-extra-arg":
			targets = append(targets, target{factory, fields, false}, target{runner, fields, true})
		default:
			targets = append(targets, target{factory, fields, false})
		}
		for _, tg := range targets {
			t.Run(name+"/"+filepath.Base(tg.binary), func(t *testing.T) {
				home := scratchDir(t)
				out := run(t, home, cleanEnv(home), time.Minute, tg.binary, tg.args...)
				if out.timedOut {
					t.Fatalf("did not finish: %s", out)
				}
				gotErr := strings.ReplaceAll(out.stderr, home, "<CWD>")
				if out.code != wantCode {
					t.Errorf("exit %d, baseline %d\n%s", out.code, wantCode, out)
				}
				if got, want := canonicalHelp(out.stdout, tg.runner, false), canonicalHelp(wantOut, tg.runner, true); got != want {
					t.Errorf("stdout differs from the baseline\n--- baseline\n%s\n--- got\n%s", want, got)
				}
				if got, want := canonicalHelp(gotErr, tg.runner, false), canonicalHelp(wantErr, tg.runner, true); got != want {
					t.Errorf("stderr differs from the baseline\n--- baseline\n%s\n--- got\n%s", want, got)
				}
			})
		}
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// TC-022 (FR-005, AC-003): the global --config flag keeps its name and type on
// both programs, and each program names its own default file in the help.
func TestFR005_ConfigFlagDefaults(t *testing.T) {
	factory, runner := binaries(t)
	home := scratchDir(t)
	for binary, want := range map[string]string{factory: "default config.yaml", runner: "default runner.yaml"} {
		out := run(t, home, cleanEnv(home), time.Minute, binary, "--help")
		line := configFlagLine.FindString(out.stdout)
		if out.code != 0 || !strings.Contains(line, "--config string") || !strings.Contains(line, want) {
			t.Errorf("%s --help: --config line %q lacks %q\n%s", filepath.Base(binary), line, want, out)
		}
	}
}
