package cli

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/codedone-organization/m-factory/runner/internal/dockerrunner"
)

func writeConfigFile(t *testing.T, directory, name, body string) string {
	t.Helper()
	path := filepath.Join(directory, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const runnerConfigBody = "control_plane: http://127.0.0.1:1\ntoken_file: runner.token\nlogin: true\n"

func TestKubernetesRunnerValidatesItsConfiguration(t *testing.T) {
	path := writeConfigFile(t, t.TempDir(), "runner.yaml", "control_plane: http://127.0.0.1:1\ntoken_file: runner.token\nenv: [ANTHROPIC_API_KEY]\n\nkubernetes:\n  secret: s\n")
	var stderr bytes.Buffer
	if exitCode := Execute(t.Context(), []string{"start", "--config=" + path}, strings.NewReader(""), &bytes.Buffer{}, &stderr, "test"); exitCode != 2 || !strings.Contains(stderr.String(), "explicit context") {
		t.Fatalf("exit code = %d, stderr = %q", exitCode, stderr.String())
	}
}

func installFakeDockerCLI(t *testing.T, runtimes string) {
	t.Helper()
	bin := t.TempDir()
	script := `#!/bin/sh
case "$1" in
  info)
    printf '%s' '` + runtimes + `'
    exit 0
    ;;
  run)
    if echo "$*" | grep -q -- "--entrypoint sh"; then
      printf 'claude\n'
      exit 0
    fi
    # Find exchange mount and write a succeeded result.json for runner check.
    exchange=""
    prev=""
    for arg in "$@"; do
      if [ "$prev" = "-v" ]; then
        case "$arg" in
          *:/exchange:rw) exchange="${arg%:/exchange:rw}" ;;
        esac
      fi
      prev="$arg"
    done
    if [ -n "$exchange" ]; then
      printf '{"State":"succeeded"}' > "$exchange/result.json"
    fi
    exit 0
    ;;
  ps)
    exit 0
    ;;
  rm)
    exit 0
    ;;
esac
exit 1
`
	dockerPath := filepath.Join(bin, "docker")
	if err := os.WriteFile(dockerPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestDockerRunnerStartAndCheckValidateRuntimeAndDefaults(t *testing.T) {
	t.Setenv("GITEA_TOKEN", "fixture")
	t.Setenv("ANTHROPIC_API_KEY", "fixture-key")

	t.Run("missing runsc fails on start and check", func(t *testing.T) {
		installFakeDockerCLI(t, `{"runc":{"path":"runc"}}`)
		dir := t.TempDir()
		writeConfigFile(t, dir, "runner.token", "token\n")
		path := writeConfigFile(t, dir, "runner.yaml", "control_plane: http://127.0.0.1:1\ntoken_file: runner.token\ndocker:\n  image: ghcr.io/codedone-organization/m-factory-runner:latest\n  runtime: runsc\n  env: [ANTHROPIC_API_KEY]\n")
		for _, args := range [][]string{
			{"start", "--config=" + path},
			{"check", "--repo=owner/repo", "--gitea-url=http://127.0.0.1:1", "--config=" + path},
		} {
			var stderr bytes.Buffer
			if exitCode := Execute(t.Context(), args, strings.NewReader(""), &bytes.Buffer{}, &stderr, "test"); exitCode != 2 || !strings.Contains(stderr.String(), `"runsc" is not installed`) {
				t.Fatalf("args=%v exit=%d stderr=%q", args, exitCode, stderr.String())
			}
		}
	})

	t.Run("vanilla docker starts and checks with linux runc note", func(t *testing.T) {
		installFakeDockerCLI(t, `{"runc":{"path":"runc"}}`)
		dir := t.TempDir()
		writeConfigFile(t, dir, "runner.token", "token\n")
		path := writeConfigFile(t, dir, "runner.yaml", "control_plane: http://127.0.0.1:1\ntoken_file: runner.token\ndocker:\n  image: ghcr.io/codedone-organization/m-factory-runner:latest\n  env: [ANTHROPIC_API_KEY]\n")

		var stdout, stderr bytes.Buffer
		if exitCode := Execute(t.Context(), []string{"check", "--repo=owner/repo", "--gitea-url=http://127.0.0.1:1", "--config=" + path}, strings.NewReader(""), &stdout, &stderr, "test"); exitCode != 0 {
			t.Fatalf("check exit=%d stdout=%q stderr=%q", exitCode, stdout.String(), stderr.String())
		}
		if !strings.Contains(stdout.String(), "ok: a step reached owner/repo, with 1 variables from env") {
			t.Fatalf("check stdout=%q", stdout.String())
		}
		if runtime.GOOS == "linux" && (!strings.Contains(stderr.String(), "runc") || !strings.Contains(stderr.String(), "runsc")) {
			t.Fatalf("expected Linux runc note in stderr, got %q", stderr.String())
		}

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		startErr := &cancelOnConnect{cancel: cancel}
		if exitCode := Execute(ctx, []string{"start", "--config=" + path}, strings.NewReader(""), &bytes.Buffer{}, startErr, "test"); exitCode != 0 {
			t.Fatalf("start exit=%d stderr=%q", exitCode, startErr.String())
		}
	})

	t.Run("installed runsc succeeds on check", func(t *testing.T) {
		installFakeDockerCLI(t, `{"runc":{"path":"runc"},"runsc":{"path":"/usr/bin/runsc"}}`)
		dir := t.TempDir()
		writeConfigFile(t, dir, "runner.token", "token\n")
		path := writeConfigFile(t, dir, "runner.yaml", "control_plane: http://127.0.0.1:1\ntoken_file: runner.token\ndocker:\n  image: ghcr.io/codedone-organization/m-factory-runner:latest\n  runtime: runsc\n  env: [ANTHROPIC_API_KEY]\n")

		var stdout, stderr bytes.Buffer
		if exitCode := Execute(t.Context(), []string{"check", "--repo=owner/repo", "--gitea-url=http://127.0.0.1:1", "--config=" + path}, strings.NewReader(""), &stdout, &stderr, "test"); exitCode != 0 {
			t.Fatalf("check exit=%d stdout=%q stderr=%q", exitCode, stdout.String(), stderr.String())
		}
		if strings.Contains(stderr.String(), "default runtime (runc)") {
			t.Fatalf("unexpected runc note when runsc is configured: %q", stderr.String())
		}
	})
}

func TestDockerRunnerStartSweepsOrphansAndCheckDoesNot(t *testing.T) {
	t.Setenv("GITEA_TOKEN", "fixture")
	t.Setenv("ANTHROPIC_API_KEY", "fixture-key")

	dir := t.TempDir()
	dataDir := filepath.Join(dir, ".m-factory", "runner")
	runnerID := dockerrunner.RunnerID(dataDir)
	logFile := filepath.Join(t.TempDir(), "docker-calls.log")
	orphanMarker := filepath.Join(t.TempDir(), "orphan-present")
	if err := os.WriteFile(orphanMarker, []byte("alive"), 0o600); err != nil {
		t.Fatal(err)
	}

	bin := t.TempDir()
	script := `#!/bin/sh
printf '%s\n' "$*" >> "` + logFile + `"
case "$1" in
  info)
    printf '%s' '{"runc":{"path":"runc"}}'
    exit 0
    ;;
  ps)
    if [ -f "` + orphanMarker + `" ] && echo "$*" | grep -q -- "label=m-factory.managed-by=m-factory" && echo "$*" | grep -q -- "label=m-factory.runner-id=` + runnerID + `"; then
      printf 'm-factory-run_111111111111111111111111\n'
    fi
    exit 0
    ;;
  rm)
    if [ "$3" = "m-factory-run_111111111111111111111111" ]; then
      rm -f "` + orphanMarker + `"
    fi
    exit 0
    ;;
  run)
    if echo "$*" | grep -q -- "--entrypoint sh"; then
      printf 'claude\n'
      exit 0
    fi
    exchange=""
    prev=""
    for arg in "$@"; do
      if [ "$prev" = "-v" ]; then
        case "$arg" in
          *:/exchange:rw) exchange="${arg%:/exchange:rw}" ;;
        esac
      fi
      prev="$arg"
    done
    if [ -n "$exchange" ]; then
      printf '{"State":"succeeded"}' > "$exchange/result.json"
    fi
    exit 0
    ;;
esac
exit 1
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var (
		mu              sync.Mutex
		sweptBeforePoll bool
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/runners/poll") {
			_, err := os.Stat(orphanMarker)
			mu.Lock()
			sweptBeforePoll = os.IsNotExist(err)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			cancel()
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(server.Close)

	writeConfigFile(t, dir, "runner.token", "token\n")
	cfgPath := writeConfigFile(t, dir, "runner.yaml", "control_plane: "+server.URL+"\ntoken_file: runner.token\ndocker:\n  image: ghcr.io/codedone-organization/m-factory-runner:latest\n  env: [ANTHROPIC_API_KEY]\n")

	// 1. `m-runner check` must NOT sweep or remove existing containers.
	var checkOut, checkErr bytes.Buffer
	if exitCode := Execute(t.Context(), []string{"check", "--repo=owner/repo", "--gitea-url=http://127.0.0.1:1", "--config=" + cfgPath}, strings.NewReader(""), &checkOut, &checkErr, "test"); exitCode != 0 {
		t.Fatalf("check exit=%d stdout=%q stderr=%q", exitCode, checkOut.String(), checkErr.String())
	}
	if _, err := os.Stat(orphanMarker); err != nil {
		t.Fatalf("runner check removed existing orphan container: %v", err)
	}
	callsAfterCheck, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(callsAfterCheck), "\nps ") || strings.HasPrefix(string(callsAfterCheck), "ps ") || strings.Contains(string(callsAfterCheck), "rm -f m-factory-run_111111111111111111111111") {
		t.Fatalf("runner check invoked orphan sweep:\n%s", callsAfterCheck)
	}

	// 2. `m-runner start` sweeps this runner's orphaned containers before polling.
	var startErr bytes.Buffer
	if exitCode := Execute(ctx, []string{"start", "--config=" + cfgPath}, strings.NewReader(""), &bytes.Buffer{}, &startErr, "test"); exitCode != 0 {
		t.Fatalf("start exit=%d stderr=%q", exitCode, startErr.String())
	}
	mu.Lock()
	gotSwept := sweptBeforePoll
	mu.Unlock()
	if !gotSwept {
		t.Fatal("runner start did not sweep orphan container before first poll")
	}
	if !strings.Contains(startErr.String(), "removed orphaned docker container m-factory-run_111111111111111111111111") {
		t.Fatalf("runner start stderr missing sweep log:\n%s", startErr.String())
	}
}

func TestRunnerStartReadsTokenFileAndStopsOnCancellation(t *testing.T) {
	t.Setenv("GITEA_TOKEN", "fixture")
	directory := t.TempDir()
	path := writeConfigFile(t, directory, "runner.yaml", runnerConfigBody+"\n")
	var stderr bytes.Buffer
	if exitCode := Execute(t.Context(), []string{"start", "--config=" + path}, strings.NewReader(""), &bytes.Buffer{}, &stderr, "test"); exitCode != 2 || !strings.Contains(stderr.String(), "runner.token") {
		t.Fatalf("exit code = %d, stderr = %q", exitCode, stderr.String())
	}
	writeConfigFile(t, directory, "runner.token", "token\n")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	stderr.Reset()
	if exitCode := Execute(ctx, []string{"start", "--config=" + path}, strings.NewReader(""), &bytes.Buffer{}, &stderr, "test"); exitCode != 0 {
		t.Fatalf("exit code = %d, stderr = %q", exitCode, stderr.String())
	}
}

func TestRunnerCheckRequiresRepositoryAndGiteaURL(t *testing.T) {
	var stderr bytes.Buffer
	if exitCode := Execute(t.Context(), []string{"check"}, strings.NewReader(""), &bytes.Buffer{}, &stderr, "test"); exitCode != 2 || !strings.Contains(stderr.String(), "repo") {
		t.Fatalf("exit code = %d, stderr = %q", exitCode, stderr.String())
	}
	t.Setenv("M_FACTORY_GITEA_URL", "")
	stderr.Reset()
	if exitCode := Execute(t.Context(), []string{"check", "--repo=owner/repo"}, strings.NewReader(""), &bytes.Buffer{}, &stderr, "test"); exitCode != 2 || !strings.Contains(stderr.String(), "--gitea-url") {
		t.Fatalf("exit code = %d, stderr = %q", exitCode, stderr.String())
	}
}

// cancelOnConnect lets runner start finish without contacting a control plane.
type cancelOnConnect struct {
	bytes.Buffer
	cancel context.CancelFunc
}

func (w *cancelOnConnect) Write(body []byte) (int, error) {
	n, err := w.Buffer.Write(body)
	if strings.Contains(w.String(), "runner connecting to") {
		w.cancel()
	}
	return n, err
}

func TestRunnerStartWarnsWithoutACodeHostToken(t *testing.T) {
	for name, tokens := range map[string][2]string{
		"missing":    {"", ""},
		"gitea set":  {"runner-token-never-printed", ""},
		"github set": {"", "runner-token-never-printed"},
	} {
		token := tokens[0] + tokens[1]
		t.Run(name, func(t *testing.T) {
			t.Setenv("GITEA_TOKEN", tokens[0])
			t.Setenv("GITHUB_TOKEN", tokens[1])
			directory := t.TempDir()
			path := writeConfigFile(t, directory, "runner.yaml", runnerConfigBody)
			writeConfigFile(t, directory, "runner.token", "runner-token\n")
			claude := writeConfigFile(t, directory, "bin/claude", "#!/bin/sh\nexit 0\n")
			if err := os.Chmod(claude, 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", filepath.Dir(claude)+string(os.PathListSeparator)+os.Getenv("PATH"))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			stderr := &cancelOnConnect{cancel: cancel}
			if exitCode := Execute(ctx, []string{"start", "--config=" + path}, strings.NewReader(""), &bytes.Buffer{}, stderr, "test"); exitCode != 0 {
				t.Fatalf("exit = %d, stderr = %s", exitCode, stderr.String())
			}
			warned := strings.Contains(stderr.String(), "neither GITEA_TOKEN nor GITHUB_TOKEN is set")
			if warned != (token == "") {
				t.Fatalf("warned = %v with token %q:\n%s", warned, token, stderr.String())
			}
			if token != "" && strings.Contains(stderr.String(), token) {
				t.Fatal("token printed")
			}
		})
	}
}

func TestRunnerStartDiagnosticsAndMissingEnv(t *testing.T) {
	t.Run("logs discovered harnesses and labels on startup", func(t *testing.T) {
		t.Setenv("GITEA_TOKEN", "fixture")
		directory := t.TempDir()
		bin := filepath.Join(directory, "bin")
		for _, name := range []string{"claude", "codex"} {
			tool := writeConfigFile(t, directory, "bin/"+name, "#!/bin/sh\nexit 0\n")
			if err := os.Chmod(tool, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("PATH", bin)
		path := writeConfigFile(t, directory, "runner.yaml", runnerConfigBody+"labels: [macos, gpu]\n")
		writeConfigFile(t, directory, "runner.token", "token\n")

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		stderr := &cancelOnConnect{cancel: cancel}
		if exitCode := Execute(ctx, []string{"start", "--config=" + path}, strings.NewReader(""), &bytes.Buffer{}, stderr, "test"); exitCode != 0 {
			t.Fatalf("exit code = %d, stderr = %q", exitCode, stderr.String())
		}
		out := stderr.String()
		if !strings.Contains(out, "m-runner: runner harnesses: claude, codex; labels: gpu, macos") {
			t.Fatalf("stderr = %q", out)
		}
		if strings.Contains(out, "no agent harnesses found") {
			t.Fatalf("unexpected zero-harness warning:\n%s", out)
		}
	})

	t.Run("warns when zero harnesses are found on PATH", func(t *testing.T) {
		t.Setenv("GITEA_TOKEN", "fixture")
		directory := t.TempDir()
		t.Setenv("PATH", t.TempDir())
		path := writeConfigFile(t, directory, "runner.yaml", runnerConfigBody)
		writeConfigFile(t, directory, "runner.token", "token\n")

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		stderr := &cancelOnConnect{cancel: cancel}
		if exitCode := Execute(ctx, []string{"start", "--config=" + path}, strings.NewReader(""), &bytes.Buffer{}, stderr, "test"); exitCode != 0 {
			t.Fatalf("exit code = %d, stderr = %q", exitCode, stderr.String())
		}
		out := stderr.String()
		for _, want := range []string{
			"m-runner: runner harnesses: none; labels: none",
			"m-runner: warning: no agent harnesses found on PATH (checked: agy, claude, codex, pi)",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("stderr missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("missing env variable error is actionable", func(t *testing.T) {
		t.Setenv("ANTHROPIC_API_KEY", "")
		directory := t.TempDir()
		path := writeConfigFile(t, directory, "runner.yaml", "control_plane: http://127.0.0.1:1\ntoken_file: runner.token\nenv: [ANTHROPIC_API_KEY]\n")
		writeConfigFile(t, directory, "runner.token", "token\n")

		var stderr bytes.Buffer
		exitCode := Execute(t.Context(), []string{"start", "--config=" + path}, strings.NewReader(""), &bytes.Buffer{}, &stderr, "test")
		if exitCode != 2 {
			t.Fatalf("exit code = %d, stderr = %q", exitCode, stderr.String())
		}
		for _, want := range []string{"ANTHROPIC_API_KEY", "runner.yaml", "login: true"} {
			if !strings.Contains(stderr.String(), want) {
				t.Fatalf("stderr missing %q:\n%s", want, stderr.String())
			}
		}
	})
}
