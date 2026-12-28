package tickets

import (
	"errors"
	"strings"
	"testing"
)

func TestTagsAreCreatedOnFirstUseWithTheirOwnColour(t *testing.T) {
	store := openStore(t)
	first := createTicket(t, store, "api:tag:1")
	second := createTicket(t, store, "api:tag:2")

	tags, err := store.SetTicketTags(t.Context(), first.ID, []string{"  backend  ", "срочно", "Backend"})
	if err != nil {
		t.Fatal(err)
	}
	if len(tags) != 2 || tags[0].Name != "backend" || tags[1].Name != "срочно" || tags[0].Color == tags[1].Color {
		t.Fatalf("tags = %+v", tags)
	}
	// The same name in another case is the same tag, with the same colour.
	again, err := store.SetTicketTags(t.Context(), second.ID, []string{"BACKEND"})
	if err != nil || len(again) != 1 || again[0] != tags[0] {
		t.Fatalf("again = %+v, err = %v", again, err)
	}
	all, err := store.Tags(t.Context())
	if err != nil || len(all) != 2 {
		t.Fatalf("all = %+v, err = %v", all, err)
	}

	page, err := store.ListTicketsPage(t.Context(), TicketFilter{Tag: "backend"})
	if err != nil || page.Total != 2 || page.Counts.Queued != 2 {
		t.Fatalf("backend page = %+v, err = %v", page, err)
	}
	page, err = store.ListTicketsPage(t.Context(), TicketFilter{Tag: "срочно"})
	if err != nil || page.Total != 1 || page.Tickets[0].ID != first.ID || page.Counts.Queued != 1 {
		t.Fatalf("срочно page = %+v, err = %v", page, err)
	}
	if err := store.WithTags(t.Context(), page.Tickets); err != nil || len(page.Tickets[0].Tags) != 2 {
		t.Fatalf("with tags = %+v, err = %v", page.Tickets, err)
	}

	// Clearing a job's tags keeps the tags themselves.
	if cleared, err := store.SetTicketTags(t.Context(), first.ID, nil); err != nil || len(cleared) != 0 {
		t.Fatalf("cleared = %+v, err = %v", cleared, err)
	}
	if all, _ := store.Tags(t.Context()); len(all) != 2 {
		t.Fatalf("tags after clear = %+v", all)
	}
}

func TestTagNamesAreChecked(t *testing.T) {
	store := openStore(t)
	ticket := createTicket(t, store, "api:tag:bad")
	for _, names := range [][]string{{"  "}, {"a,b"}, {strings.Repeat("я", MaxTagRunes+1)}, {"1", "2", "3", "4", "5", "6", "7", "8", "9", "10", "11"}} {
		if _, err := store.SetTicketTags(t.Context(), ticket.ID, names); !errors.Is(err, ErrInvalidTag) {
			t.Fatalf("%q: err = %v", names, err)
		}
	}
	if _, err := store.SetTicketTags(t.Context(), "t_missing", []string{"x"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing ticket err = %v", err)
	}
}
