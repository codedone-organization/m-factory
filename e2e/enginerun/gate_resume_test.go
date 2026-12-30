package enginerun

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codedone-organization/m-factory/controlplane/engine"
	"github.com/codedone-organization/m-factory/controlplane/factory"
	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/codedone-organization/m-factory/runner/runner"
	"github.com/codedone-organization/m-factory/shared/protocol"
	"github.com/codedone-organization/m-factory/testkit/fakeforge"
)

func TestGateSurvivesStoreReopenAndResumesOnDifferentRunner(t *testing.T) {
	// Set up a real bare git repository for end-to-end checkpoint capture and resume.
	bare := filepath.Join(t.TempDir(), "remote.git")
	seed := t.TempDir()
	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + t.TempDir(),
			"GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=tester",
			"GIT_AUTHOR_EMAIL=tester@example.test",
			"GIT_COMMITTER_NAME=tester",
			"GIT_COMMITTER_EMAIL=tester@example.test",
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit(filepath.Dir(bare), "init", "--bare", "--initial-branch=main", bare)
	runGit(seed, "init", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(seed, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(seed, "add", "README.md")
	runGit(seed, "commit", "-m", "Initial")
	runGit(seed, "remote", "add", "origin", bare)
	runGit(seed, "push", "-u", "origin", "main")

	checkout := `git clone --quiet '` + bare + `' . && (git switch "$M_FACTORY_BRANCH" 2>/dev/null || git switch -c "$M_FACTORY_BRANCH")`
	fac := &factory.Factory{Presets: map[string]factory.Preset{
		"feature": {
			Name:    "feature",
			Timeout: time.Hour,
			Steps: []protocol.Step{
				{Name: "checkout", Run: checkout},
				{Name: "spec", Run: `
echo "from runner-a" > work.txt
git add work.txt
git commit -m "Draft spec work"
printf '# Approved Spec\nShip feature.\n' > "$M_FACTORY_DIR/spec.md"
`},
				{
					Name: "approve-spec",
					Gate: &protocol.Gate{
						Message:       "Build this spec?",
						TimeoutMillis: (72 * time.Hour).Milliseconds(),
						Details:       "spec.md",
					},
				},
				{Name: "implement", Run: `
grep -q "from runner-a" work.txt
grep -q "Ship feature." "$M_FACTORY_DIR/spec.md"
printf 'Finished on runner-b.\n' > "$M_FACTORY_DIR/result.md"
`},
			},
		},
	}}

	dbPath := filepath.Join(t.TempDir(), "m-factory.db")
	store1, err := tickets.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	store1.SetClock(func() time.Time { return now })
	gitea := fakeforge.Start(t, "bot", "tok")
	e1 := engine.New(engine.Options{Store: store1, Factory: fac, RunTimeout: time.Hour, Forges: map[string]engine.Forge{"gitea": {URL: gitea.URL(), Handle: "bot"}}})
	e1.SetClock(func() time.Time { return now })

	tk, _, err := store1.CreateTicket(t.Context(), tickets.NewTicket{
		Source:    "api",
		Repo:      "owner/repo",
		Title:     "Add feature",
		Body:      "Build it",
		Agent:     "feature",
		CreatedBy: "alice",
		SourceKey: "api:reopen:1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := e1.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}

	// Runner A claims and executes up to the gate.
	req1, err := e1.Assign(t.Context(), "runner-a", []string{protocol.StepsHarness}, nil, false)
	if err != nil || req1 == nil {
		t.Fatalf("Assign(runner-a) = (%+v, %v)", req1, err)
	}
	wsA, err := runner.PrepareWorkspace(runner.WorkspaceOptions{
		Request:     *req1,
		Root:        t.TempDir(),
		Token:       "tok",
		Environment: []string{"PATH=" + os.Getenv("PATH")},
		Home:        t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	resA := runner.RunSteps(t.Context(), *req1, wsA, t.TempDir())
	if resA.State != runner.StateWaiting || resA.GateStep != "approve-spec" || resA.Checkpoint == nil {
		t.Fatalf("resA = %+v", resA)
	}
	now = now.Add(5 * time.Minute)
	if err := e1.Complete(t.Context(), req1.RunID, protocol.Completion{
		State:       string(resA.State),
		GateStep:    resA.GateStep,
		GateDetails: resA.GateDetails,
		Checkpoint:  resA.Checkpoint,
		Stages:      resA.Stages,
	}); err != nil {
		t.Fatalf("e1.Complete: %v", err)
	}

	// Close the store completely (simulating control-plane restart).
	if err := store1.Close(); err != nil {
		t.Fatal(err)
	}

	// Reopen the store and construct a fresh Engine instance.
	store2, err := tickets.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store2.Close() })
	now = now.Add(2 * time.Hour)
	store2.SetClock(func() time.Time { return now })
	e2 := engine.New(engine.Options{Store: store2, Factory: fac, RunTimeout: time.Hour, Forges: map[string]engine.Forge{"gitea": {URL: gitea.URL(), Handle: "bot"}}})
	e2.SetClock(func() time.Time { return now })

	reloaded, err := store2.Ticket(t.Context(), tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.State != tickets.StateWaiting || reloaded.Gate == nil || reloaded.Gate.Step != "approve-spec" || reloaded.Gate.Message != "Build this spec?" || !strings.Contains(reloaded.Gate.Details, "Ship feature.") {
		t.Fatalf("reloaded ticket = %+v", reloaded)
	}

	// Approve the gate and let Runner B (a different runner with a fresh workspace) resume.
	if _, err := approveAtGate(t, store2, t.Context(), tk.ID, "alice", "looks great", "implement"); err != nil {
		t.Fatalf("ApproveGate: %v", err)
	}
	if err := e2.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	req2, err := e2.Assign(t.Context(), "runner-b", []string{protocol.StepsHarness}, nil, false)
	if err != nil || req2 == nil {
		t.Fatalf("Assign(runner-b) = (%+v, %v)", req2, err)
	}
	if req2.ResumeFromStep != "implement" || req2.Checkpoint == nil || req2.Checkpoint.BaseSHA == "" {
		t.Fatalf("req2 resume metadata = (%q, %+v)", req2.ResumeFromStep, req2.Checkpoint)
	}

	wsB, err := runner.PrepareWorkspace(runner.WorkspaceOptions{
		Request:     *req2,
		Root:        t.TempDir(),
		Token:       "tok",
		Environment: []string{"PATH=" + os.Getenv("PATH")},
		Home:        t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	resB := runner.RunSteps(t.Context(), *req2, wsB, t.TempDir())
	if resB.State != runner.StateSucceeded || resB.Report == nil || resB.Report.Summary != "Finished on runner-b." {
		t.Fatalf("resB = %+v", resB)
	}
	if err := e2.Complete(t.Context(), req2.RunID, protocol.Completion{
		State:  string(resB.State),
		Report: resB.Report,
		Stages: resB.Stages,
	}); err != nil {
		t.Fatalf("e2.Complete: %v", err)
	}

	final, err := store2.Ticket(t.Context(), tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if final.State != tickets.StateDone {
		t.Fatalf("final.State = %q, want %q", final.State, tickets.StateDone)
	}
}

// approveAtGate approves the gate a ticket waits at, whichever it is.
func approveAtGate(t *testing.T, store *tickets.Store, ctx context.Context, ticketID, by, reason, nextStep string) (tickets.Ticket, error) {
	t.Helper()
	waiting, err := store.Ticket(ctx, ticketID)
	if err != nil {
		t.Fatalf("Ticket(%s): %v", ticketID, err)
	}
	gate := ""
	if waiting.Gate != nil {
		gate = waiting.Gate.Step
	}
	return store.ApproveGate(ctx, ticketID, by, reason, gate, nextStep)
}
