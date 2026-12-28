package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/codedone-organization/m-factory/controlplane/tickets"
)

func TestTagsHTTP(t *testing.T) {
	f := newFixture(t)
	job := f.run(t, "tag-job")
	other := f.run(t, "tag-other")

	resp, body := f.call(t, http.MethodPut, "/api/v1/tickets/"+job.ID+"/tags", f.token, map[string]any{"tags": []string{"frontend", "срочно"}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("set tags = %d: %s", resp.StatusCode, body)
	}
	if resp, body := f.call(t, http.MethodPut, "/api/v1/tickets/"+job.ID+"/tags", f.token, map[string]any{"tags": []string{"a,b"}}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad tag = %d: %s", resp.StatusCode, body)
	}
	if resp, body := f.call(t, http.MethodPut, "/api/v1/tickets/t_missing/tags", f.token, map[string]any{"tags": []string{"x"}}); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing job = %d: %s", resp.StatusCode, body)
	}

	resp, body = f.call(t, http.MethodGet, "/api/v1/tags", f.token, nil)
	var listed struct {
		Tags []tickets.Tag `json:"tags"`
	}
	if err := json.Unmarshal(body, &listed); err != nil || resp.StatusCode != http.StatusOK || len(listed.Tags) != 2 || listed.Tags[0].Color == "" {
		t.Fatalf("tags = %d: %s", resp.StatusCode, body)
	}

	resp, body = f.call(t, http.MethodGet, "/api/v1/tickets?view=board&tag=frontend", f.token, nil)
	var page tickets.TicketPage
	if err := json.Unmarshal(body, &page); err != nil || len(page.Tickets) != 1 || page.Tickets[0].ID != job.ID || len(page.Tickets[0].Tags) != 2 {
		t.Fatalf("board by tag = %d: %s", resp.StatusCode, body)
	}
	resp, body = f.call(t, http.MethodGet, "/api/v1/tickets?limit=10", f.token, nil)
	page = tickets.TicketPage{}
	if err := json.Unmarshal(body, &page); err != nil || len(page.Tickets) != 2 {
		t.Fatalf("list = %d: %s", resp.StatusCode, body)
	}
	for _, ticket := range page.Tickets {
		if (ticket.ID == other.ID) != (len(ticket.Tags) == 0) {
			t.Fatalf("list tags = %+v", page.Tickets)
		}
	}
	resp, body = f.call(t, http.MethodGet, "/api/v1/tickets/"+job.ID, f.token, nil)
	var detail struct {
		Ticket tickets.Ticket `json:"ticket"`
	}
	if err := json.Unmarshal(body, &detail); err != nil || len(detail.Ticket.Tags) != 2 || detail.Ticket.Tags[0].Name != "frontend" {
		t.Fatalf("detail = %d: %s", resp.StatusCode, body)
	}
}

func TestANewJobCarriesItsTags(t *testing.T) {
	f := newFixture(t)
	f.connect(t)
	request := runRequest("tagged-run")
	request.Tags = []string{"frontend", "Срочно"}
	resp, body := f.call(t, http.MethodPost, "/m-factory/run", f.token, request)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("run = %d: %s", resp.StatusCode, body)
	}
	created := decodeJob(t, body)
	byTicket, err := f.store.TagsByTicketIDs(t.Context(), []string{created.ID})
	if err != nil || len(byTicket[created.ID]) != 2 {
		t.Fatalf("tags = %+v, err = %v", byTicket, err)
	}
	bad := runRequest("tagged-bad")
	bad.Tags = []string{"a,b"}
	if resp, body := f.call(t, http.MethodPost, "/m-factory/run", f.token, bad); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad tag = %d: %s", resp.StatusCode, body)
	}
	if found, err := f.store.TicketBySourceKey(t.Context(), "run:tagged-bad"); err == nil {
		t.Fatalf("a refused job was created: %+v", found)
	}
}
