package tickets

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// A database from before GitHub support opens with every job and project on
// Gitea, and new jobs keep the code host they were created on.
func TestOpenPutsExistingJobsAndProjectsOnGitea(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tickets.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	old, _, err := store.CreateTicket(ctx, NewTicket{Source: "api", Repo: "owner/old", Title: "Old", Body: "b", Agent: "default", CreatedBy: "t", SourceKey: "k1", IssueNumber: 3})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddProject(ctx, "owner/added", "", "t"); err != nil {
		t.Fatal(err)
	}
	store.Close()

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{`ALTER TABLE tickets DROP COLUMN forge`, `ALTER TABLE projects DROP COLUMN forge`, forgetSchemaVersion} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	db.Close()

	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, err := reopened.Ticket(ctx, old.ID)
	if err != nil || got.Forge != ForgeGitea {
		t.Fatalf("old ticket = %+v, %v; want it on gitea", got, err)
	}
	projects, err := reopened.Projects(ctx)
	if err != nil || len(projects) != 1 || projects[0].Forge != ForgeGitea {
		t.Fatalf("projects = %+v, %v", projects, err)
	}
	messages, err := reopened.UnpostedMessages(ctx)
	if err != nil || len(messages) == 0 || messages[0].Forge != ForgeGitea {
		t.Fatalf("messages = %+v, %v", messages, err)
	}

	created, _, err := reopened.CreateTicket(ctx, NewTicket{Forge: ForgeGitHub, Source: "api", Repo: "acme/app", Title: "New", Body: "b", Agent: "default", CreatedBy: "t", SourceKey: "k2"})
	if err != nil || created.Forge != ForgeGitHub {
		t.Fatalf("created = %+v, %v", created, err)
	}
	if got, _ := reopened.Ticket(ctx, created.ID); got.Forge != ForgeGitHub {
		t.Fatalf("stored forge = %q", got.Forge)
	}
	if err := reopened.AddProject(ctx, "acme/lib", ForgeGitHub, "t"); err != nil {
		t.Fatal(err)
	}
	if projects, _ = reopened.Projects(ctx); len(projects) != 2 || projects[0].Repo != "acme/lib" || projects[0].Forge != ForgeGitHub {
		t.Fatalf("projects = %+v", projects)
	}
}
