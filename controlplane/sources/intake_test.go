package sources

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codedone-organization/m-factory/controlplane/factory"
	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/codedone-organization/m-factory/shared/forge"
	"github.com/codedone-organization/m-factory/testkit/fakeforge"
)

func newIntake(t *testing.T) (*Intake, *fakeforge.Forge) {
	t.Helper()
	fake := fakeforge.Start(t, "merger", "merger-token")
	client, err := forge.New(forge.Gitea, fake.URL(), "merger-token")
	if err != nil {
		t.Fatal(err)
	}
	store, err := tickets.Open(filepath.Join(t.TempDir(), "tickets.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return &Intake{Clients: map[forge.Kind]forge.Host{forge.Gitea: client}, Store: store, DefaultPreset: "default", Repositories: []string{"owner/repo"}}, fake
}

func TestAssignFromTextHasNoIssue(t *testing.T) {
	intake, github := newIntake(t)
	ticket, created, err := intake.Assign(t.Context(), AssignRequest{RequestID: "r1", Repo: "owner/repo", Title: "Add a thing", Body: "All the detail"}, "alice")
	if err != nil || !created {
		t.Fatalf("created = %v, err = %v", created, err)
	}
	if ticket.Source != "api" || ticket.Origin != tickets.OriginAPI || ticket.SourceURL != "" || ticket.IssueNumber != 0 || ticket.Title != "Add a thing" || ticket.CreatedBy != "alice" || ticket.Agent != "default" {
		t.Fatalf("ticket = %+v", ticket)
	}
	if len(github.Calls()) != 0 {
		t.Fatalf("calls = %v", github.Calls())
	}
}

func TestAssignFromIssueReadsIt(t *testing.T) {
	intake, github := newIntake(t)
	github.SetIssue(5, "Broken login", "Login fails on Safari")
	ticket, created, err := intake.Assign(t.Context(), AssignRequest{RequestID: "r1", Repo: "OWNER/repo", IssueNumber: 5}, "alice")
	if err != nil || !created || ticket.IssueNumber != 5 || ticket.Title != "Broken login" || ticket.Repo != "owner/repo" {
		t.Fatalf("ticket = %+v, created = %v, err = %v", ticket, created, err)
	}
	if ticket.Origin != tickets.OriginAPI || ticket.SourceURL != github.URL()+"/owner/repo/issues/5" {
		t.Fatalf("source = %q, link = %q", ticket.Origin, ticket.SourceURL)
	}
	entries, _ := intake.Store.Entries(t.Context(), ticket.ID)
	if !strings.Contains(entries[0].Body, "Login fails on Safari") || entries[1].Kind != tickets.EntryMessage {
		t.Fatalf("entries = %+v", entries)
	}
}

func TestRetriedAssignReturnsTheSameTicketWithoutGitea(t *testing.T) {
	intake, github := newIntake(t)
	first, _, err := intake.Assign(t.Context(), AssignRequest{RequestID: "r1", Repo: "owner/repo", IssueNumber: 5}, "alice")
	if err != nil {
		t.Fatal(err)
	}
	calls := len(github.Calls())
	again, created, err := intake.Assign(t.Context(), AssignRequest{RequestID: "r1", Repo: "owner/repo", IssueNumber: 5}, "alice")
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("again = %+v, created = %v, err = %v", again, created, err)
	}
	other, created, err := intake.Assign(t.Context(), AssignRequest{RequestID: "r2", Repo: "owner/repo", IssueNumber: 5}, "bob")
	if err != nil || created || other.ID != first.ID {
		t.Fatalf("other = %+v, created = %v, err = %v", other, created, err)
	}
	if len(github.Calls()) != calls {
		t.Fatalf("Gitea was called again: %v", github.Calls()[calls:])
	}
}

func TestRetriedTextAssignAfterTheTicketEndedReturnsIt(t *testing.T) {
	intake, _ := newIntake(t)
	first, _, err := intake.Assign(t.Context(), AssignRequest{RequestID: "r1", Repo: "owner/repo", Title: "T", Body: "B"}, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := intake.Store.Cancel(t.Context(), first.ID, "alice"); err != nil {
		t.Fatal(err)
	}
	again, created, err := intake.Assign(t.Context(), AssignRequest{RequestID: "r1", Repo: "owner/repo", Title: "T", Body: "B"}, "alice")
	if err != nil || created || again.ID != first.ID || again.State != tickets.StateCancelled {
		t.Fatalf("again = %+v, created = %v, err = %v", again, created, err)
	}
}

func TestAssignRejectsBadRequests(t *testing.T) {
	intake, github := newIntake(t)
	github.SetIssuePR(9)
	github.RemoveIssue(404)
	for name, request := range map[string]AssignRequest{
		"no request id":    {Repo: "owner/repo", Title: "T", Body: "B"},
		"long request id":  {RequestID: strings.Repeat("x", maxRequestIDBytes+1), Repo: "owner/repo", Title: "T", Body: "B"},
		"not connected":    {RequestID: "r", Repo: "other/repo", Title: "T", Body: "B"},
		"nothing":          {RequestID: "r", Repo: "owner/repo"},
		"title only":       {RequestID: "r", Repo: "owner/repo", Title: "T"},
		"body only":        {RequestID: "r", Repo: "owner/repo", Body: "B"},
		"blank text":       {RequestID: "r", Repo: "owner/repo", Title: " ", Body: " "},
		"issue and text":   {RequestID: "r", Repo: "owner/repo", IssueNumber: 5, Title: "T", Body: "B"},
		"negative issue":   {RequestID: "r", Repo: "owner/repo", IssueNumber: -1},
		"pull request":     {RequestID: "r", Repo: "owner/repo", IssueNumber: 9},
		"no such an issue": {RequestID: "r", Repo: "owner/repo", IssueNumber: 404},
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := intake.Assign(t.Context(), request, "alice"); !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

func TestAssignReportsGiteaFailureAsNotTheCallersFault(t *testing.T) {
	intake, github := newIntake(t)
	github.Fail(401, "invalid token")
	_, _, err := intake.Assign(t.Context(), AssignRequest{RequestID: "r", Repo: "owner/repo", IssueNumber: 5}, "alice")
	if err == nil || errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("error = %v", err)
	}
}

// A repository added in the web app takes jobs like one in config.yaml, and
// stops once it is removed.
func TestAssignAcceptsARepositoryAddedInTheApp(t *testing.T) {
	intake, _ := newIntake(t)
	ctx := t.Context()
	request := AssignRequest{RequestID: "r1", Repo: "owner/added", Title: "Add a thing", Body: "All the detail"}
	if _, _, err := intake.Assign(ctx, request, "alice"); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("before adding, err = %v", err)
	}
	if err := intake.Store.AddProject(ctx, "owner/added", "", "alice"); err != nil {
		t.Fatal(err)
	}
	if connected, err := intake.Connected(ctx); err != nil || strings.Join(connected, ",") != "owner/repo,owner/added" {
		t.Fatalf("connected = %v, err = %v", connected, err)
	}
	if ticket, created, err := intake.Assign(ctx, request, "alice"); err != nil || !created || ticket.Repo != "owner/added" {
		t.Fatalf("ticket = %+v, created = %v, err = %v", ticket, created, err)
	}
	if _, err := intake.Store.RemoveProject(ctx, "owner/added"); err != nil {
		t.Fatal(err)
	}
	request.RequestID = "r2"
	if _, _, err := intake.Assign(ctx, request, "alice"); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("after removing, err = %v", err)
	}
}

func usagePresets(name string) (factory.Preset, bool) {
	switch name {
	case "default":
		return factory.Preset{Name: "default", Usage: []string{factory.UsageJob}}, true
	case "auto":
		return factory.Preset{Name: "auto", Usage: []string{factory.UsageAutomation}}, true
	}
	return factory.Preset{}, false
}

func TestJobsRejectAutomationOnlyPipelines(t *testing.T) {
	intake, _ := newIntake(t)
	intake.Presets = usagePresets
	vars := map[string]string{repoVar: "owner/repo"}

	_, _, err := intake.Run(t.Context(), RunRequest{Key: "k1", Pipeline: "auto", Prompt: "do it", Vars: vars}, "alice")
	if !errors.Is(err, ErrInvalidRequest) || !strings.Contains(err.Error(), "not for jobs") {
		t.Fatalf("Run on an automation-only pipeline: err = %v", err)
	}
	_, _, err = intake.Assign(t.Context(), AssignRequest{RequestID: "r1", Repo: "owner/repo", Pipeline: "auto", Title: "T", Body: "B"}, "alice")
	if !errors.Is(err, ErrInvalidRequest) || !strings.Contains(err.Error(), "not for jobs") {
		t.Fatalf("Assign on an automation-only pipeline: err = %v", err)
	}
	if ticket, created, err := intake.Run(t.Context(), RunRequest{Key: "k2", Pipeline: "default", Prompt: "do it", Vars: vars}, "alice"); err != nil || !created || ticket.Agent != "default" {
		t.Fatalf("Run on a job pipeline: ticket = %+v, created = %v, err = %v", ticket, created, err)
	}
	// A downstream trigger is not limited by usage.
	if _, created, err := intake.Trigger(t.Context(), TriggerRequest{Key: "t1", Preset: "auto", Repo: "owner/repo", Prompt: "follow up"}); err != nil || !created {
		t.Fatalf("Trigger on an automation-only pipeline: created = %v, err = %v", created, err)
	}
}

func TestAutomationsRejectJobOnlyPipelines(t *testing.T) {
	intake, _ := newIntake(t)
	intake.Presets = usagePresets
	c := newSchedule(t, "0 9 * * *")
	c.schedule.Intake = intake

	_, _, err := c.schedule.RunNow(t.Context(), "nightly", "alice", RunOverrides{Preset: "default"})
	if !errors.Is(err, ErrInvalidRequest) || !strings.Contains(err.Error(), "not for automations") {
		t.Fatalf("RunNow on a job-only pipeline: err = %v", err)
	}
	if ticket, created, err := c.schedule.RunNow(t.Context(), "nightly", "alice", RunOverrides{Preset: "auto"}); err != nil || !created {
		t.Fatalf("RunNow on an automation pipeline: ticket = %+v, created = %v, err = %v", ticket, created, err)
	}
}
