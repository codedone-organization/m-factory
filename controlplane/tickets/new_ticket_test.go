package tickets

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func createNewTicket(t *testing.T, store *Store, key string) Ticket {
	t.Helper()
	req := request(key)
	req.New = true
	ticket, created, err := store.CreateTicket(t.Context(), req)
	if err != nil || !created {
		t.Fatalf("created = %v, err = %v", created, err)
	}
	return ticket
}

func TestANewTicketWaitsUntilStarted(t *testing.T) {
	store := openStore(t)
	ticket := createNewTicket(t, store, "run:new")
	if ticket.State != StateNew {
		t.Fatalf("state = %s", ticket.State)
	}
	awaiting, err := store.TicketsAwaitingRun(t.Context())
	if err != nil || len(awaiting) != 0 {
		t.Fatalf("awaiting = %v, err = %v", awaiting, err)
	}
	if _, err := store.QueueRun(t.Context(), ticket.ID, "claude"); !errors.Is(err, ErrNotWorking) {
		t.Fatalf("queue err = %v", err)
	}

	started, err := store.StartTicket(t.Context(), ticket.ID, "alice")
	if err != nil || started.State != StateWorking {
		t.Fatalf("started = %+v, err = %v", started, err)
	}
	awaiting, err = store.TicketsAwaitingRun(t.Context())
	if err != nil || len(awaiting) != 1 || awaiting[0].ID != ticket.ID {
		t.Fatalf("awaiting = %v, err = %v", awaiting, err)
	}
	if _, err := store.StartTicket(t.Context(), ticket.ID, "alice"); !errors.Is(err, ErrNotNew) {
		t.Fatalf("second start err = %v", err)
	}
}

func TestOnlyANewTicketsPromptCanBeEdited(t *testing.T) {
	store := openStore(t)
	ticket := createNewTicket(t, store, "run:edit")
	edited, err := store.EditRequest(t.Context(), ticket.ID, "Better title", "Better title\n\nMore detail.")
	if err != nil || edited.Title != "Better title" || edited.State != StateNew {
		t.Fatalf("edited = %+v, err = %v", edited, err)
	}
	entries, err := store.Entries(t.Context(), ticket.ID)
	if err != nil {
		t.Fatal(err)
	}
	requests := 0
	for _, entry := range entries {
		if entry.Kind == EntryRequest {
			requests++
			if entry.Body != "Better title\n\nMore detail." {
				t.Fatalf("request body = %q", entry.Body)
			}
		}
	}
	if requests != 1 {
		t.Fatalf("request entries = %d", requests)
	}
	if _, err := store.EditRequest(t.Context(), ticket.ID, "x", "  "); !errors.Is(err, ErrEmptyPrompt) {
		t.Fatalf("empty err = %v", err)
	}
	if _, err := store.StartTicket(t.Context(), ticket.ID, "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.EditRequest(t.Context(), ticket.ID, "Late", "Late"); !errors.Is(err, ErrNotNew) {
		t.Fatalf("edit after start err = %v", err)
	}
}

func TestANewTicketIsOnTheBoardAndCanBeCancelled(t *testing.T) {
	store := openStore(t)
	ticket := createNewTicket(t, store, "run:board")
	page, err := store.ListBoardTickets(t.Context(), TicketFilter{}, 5)
	if err != nil || len(page.Tickets) != 1 || page.Tickets[0].State != StateNew {
		t.Fatalf("page = %+v, err = %v", page, err)
	}
	if page.Counts.New != 1 {
		t.Fatalf("counts = %+v", page.Counts)
	}
	cancelled, err := store.Cancel(t.Context(), ticket.ID, "alice")
	if err != nil || cancelled.State != StateCancelled {
		t.Fatalf("cancelled = %+v, err = %v", cancelled, err)
	}
}

func TestAFailedTicketStaysOnTheBoardPastTheDoneLimit(t *testing.T) {
	store := openStore(t)
	failed := createTicket(t, store, "api:failed")
	if _, _, err := store.Apply(t.Context(), failed.ID, StateWorking, Transition{State: StateFailed}); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"api:done:1", "api:done:2"} {
		ticket := createTicket(t, store, key)
		if _, _, err := store.Apply(t.Context(), ticket.ID, StateWorking, Transition{State: StateDone}); err != nil {
			t.Fatal(err)
		}
	}
	page, err := store.ListBoardTickets(t.Context(), TicketFilter{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if page.DoneTotal == nil || *page.DoneTotal != 2 || len(page.Tickets) != 2 {
		t.Fatalf("done_total = %v, tickets = %d", page.DoneTotal, len(page.Tickets))
	}
	found := false
	for _, ticket := range page.Tickets {
		found = found || ticket.ID == failed.ID
	}
	if !found {
		t.Fatal("the failed ticket left the board")
	}
}

func TestOldFinishedTicketsMoveFromTheBoardToTheArchive(t *testing.T) {
	store := openStore(t)
	finish := func(key string, state State, age time.Duration) Ticket {
		t.Helper()
		ticket := createTicket(t, store, key)
		finished, _, err := store.Apply(t.Context(), ticket.ID, StateWorking, Transition{State: state})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.q().ExecContext(t.Context(), `UPDATE tickets SET updated_at=? WHERE id=?`, stamp(time.Now().Add(-age)), finished.ID); err != nil {
			t.Fatal(err)
		}
		return finished
	}
	recent := finish("api:recent", StateDone, 24*time.Hour)
	old := finish("api:old", StateDone, 8*24*time.Hour)
	oldCancelled := finish("api:old-cancelled", StateCancelled, 9*24*time.Hour)
	oldFailed := finish("api:old-failed", StateFailed, 30*24*time.Hour)
	cutoff := time.Now().Add(-7 * 24 * time.Hour)

	ids := func(found []Ticket) []string {
		var out []string
		for _, ticket := range found {
			out = append(out, ticket.ID)
		}
		slices.Sort(out)
		return out
	}

	board, err := store.ListBoardTickets(t.Context(), TicketFilter{Archive: ArchiveExclude, ArchiveBefore: cutoff}, 20)
	if err != nil {
		t.Fatal(err)
	}
	// A failed job stays on the board however old it is.
	if want := ids([]Ticket{recent, oldFailed}); !slices.Equal(ids(board.Tickets), want) || *board.DoneTotal != 1 {
		t.Fatalf("board = %v, done_total = %d, want %v and 1", ids(board.Tickets), *board.DoneTotal, want)
	}

	archive, err := store.ListTicketsPage(t.Context(), TicketFilter{Archive: ArchiveOnly, ArchiveBefore: cutoff, Sort: "updated"})
	if err != nil {
		t.Fatal(err)
	}
	if want := ids([]Ticket{old, oldCancelled}); !slices.Equal(ids(archive.Tickets), want) || archive.Total != 2 {
		t.Fatalf("archive = %v (total %d), want %v", ids(archive.Tickets), archive.Total, want)
	}
	if archive.Tickets[0].ID != old.ID {
		t.Errorf("the archive is not newest first: %v", ids(archive.Tickets))
	}

	everything, err := store.ListTicketsPage(t.Context(), TicketFilter{ArchiveBefore: cutoff})
	if err != nil || everything.Total != 4 {
		t.Fatalf("without an archive mode every ticket is listed: total = %d, err = %v", everything.Total, err)
	}
}

func TestSearchFindsTicketsByTitleRepoTagAndPullRequestInAnyCase(t *testing.T) {
	store := openStore(t)
	create := func(key, title, repo string) Ticket {
		t.Helper()
		ticket, _, err := store.CreateTicket(t.Context(), NewTicket{Source: "api", Origin: "api", Repo: repo, Title: title, Body: "Do it", Agent: "default", CreatedBy: "alice", SourceKey: key})
		if err != nil {
			t.Fatal(err)
		}
		return ticket
	}
	russian := create("api:ru", "Исправить Кнопку входа", "acme/web")
	percent := create("api:percent", "Raise coverage to 100% for the parser", "acme/parser")
	underscore := create("api:underscore", "Rename snake_case helpers", "acme/lib")
	tagged := create("api:tag", "Unrelated work", "acme/other")
	if _, err := store.SetTicketTags(t.Context(), tagged.ID, []string{"Срочно"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.q().ExecContext(t.Context(), `UPDATE tickets SET pr_number=? WHERE id=?`, 4242, underscore.ID); err != nil {
		t.Fatal(err)
	}

	find := func(search string) []string {
		t.Helper()
		page, err := store.ListTicketsPage(t.Context(), TicketFilter{Search: search})
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, ticket := range page.Tickets {
			ids = append(ids, ticket.ID)
		}
		return ids
	}
	for name, test := range map[string]struct {
		search string
		want   []string
	}{
		"a Cyrillic word in any case":     {"КНОПКУ", []string{russian.ID}},
		"lower case finds title case":     {"исправить", []string{russian.ID}},
		"the repository":                  {"ACME/PARSER", []string{percent.ID}},
		"a tag, in Cyrillic":              {"срочно", []string{tagged.ID}},
		"a pull request number":           {"4242", []string{underscore.ID}},
		"the ticket's ID":                 {strings.ToUpper(percent.ID), []string{percent.ID}},
		"a percent sign is literal":       {"100%", []string{percent.ID}},
		"an underscore is literal":        {"snake_case", []string{underscore.ID}},
		"an underscore does not wildcard": {"snake?case", nil},
		"a lone percent is literal":       {"%", []string{percent.ID}},
		"surrounding spaces are ignored":  {"  кнопк  ", []string{russian.ID}},
		"nothing matches":                 {"zzz-nothing", nil},
	} {
		if got := find(test.search); !slices.Equal(got, test.want) {
			t.Errorf("%s: search %q found %v, want %v", name, test.search, got, test.want)
		}
	}
	if got := find("   "); len(got) != 4 {
		t.Errorf("a blank search must not filter: found %d of 4", len(got))
	}

	// The search combines with the other filters.
	page, err := store.ListTicketsPage(t.Context(), TicketFilter{Search: "acme", Repo: "acme/lib"})
	if err != nil || len(page.Tickets) != 1 || page.Tickets[0].ID != underscore.ID {
		t.Fatalf("search with a repo filter = %+v, err = %v", page.Tickets, err)
	}
}

func TestAFinishedTicketCanBeArchivedByHandAndRunningItAgainBringsItBack(t *testing.T) {
	store := openStore(t)
	cutoff := time.Now().Add(-7 * 24 * time.Hour)
	ticket := createTicket(t, store, "api:manual")

	// A job that is still going cannot be archived.
	if _, err := store.ArchiveTicket(t.Context(), ticket.ID); !errors.Is(err, ErrNotFinished) {
		t.Fatalf("archiving a working ticket: err = %v, want ErrNotFinished", err)
	}
	if _, err := store.ArchiveTicket(t.Context(), "t_missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("archiving a missing ticket: err = %v, want ErrNotFound", err)
	}
	if _, _, err := store.Apply(t.Context(), ticket.ID, StateWorking, Transition{State: StateDone}); err != nil {
		t.Fatal(err)
	}
	if archived, err := store.IsArchived(t.Context(), ticket.ID, cutoff); err != nil || archived {
		t.Fatalf("a job finished just now is archived = %v, err = %v", archived, err)
	}

	before, err := store.Ticket(t.Context(), ticket.ID)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 { // archiving twice is the same as once
		if _, err := store.ArchiveTicket(t.Context(), ticket.ID); err != nil {
			t.Fatal(err)
		}
	}
	if archived, err := store.IsArchived(t.Context(), ticket.ID, cutoff); err != nil || !archived {
		t.Fatalf("archived by hand = %v, err = %v", archived, err)
	}
	after, err := store.Ticket(t.Context(), ticket.ID)
	if err != nil || !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("archiving must not change updated_at: %v -> %v (err %v)", before.UpdatedAt, after.UpdatedAt, err)
	}

	board, err := store.ListBoardTickets(t.Context(), TicketFilter{Archive: ArchiveExclude, ArchiveBefore: cutoff}, 20)
	if err != nil || len(board.Tickets) != 0 {
		t.Fatalf("the archived job is still on the board: %+v, err = %v", board.Tickets, err)
	}
	archive, err := store.ListTicketsPage(t.Context(), TicketFilter{Archive: ArchiveOnly, ArchiveBefore: cutoff})
	if err != nil || archive.Total != 1 {
		t.Fatalf("archive total = %d, err = %v", archive.Total, err)
	}

	// Running it again puts it back on the board, and it stays there once it ends.
	if _, err := store.Rerun(t.Context(), ticket.ID, "alice"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Apply(t.Context(), ticket.ID, StateWorking, Transition{State: StateDone}); err != nil {
		t.Fatal(err)
	}
	if archived, err := store.IsArchived(t.Context(), ticket.ID, cutoff); err != nil || archived {
		t.Fatalf("a job run again is archived = %v, err = %v", archived, err)
	}
}
