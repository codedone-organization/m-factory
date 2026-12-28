package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/codedone-organization/m-factory/controlplane/internal/jobs"
	"github.com/codedone-organization/m-factory/controlplane/tickets"
)

func TestANewJobWaitsForAPersonToEditAndStartIt(t *testing.T) {
	f := newFixture(t)
	f.connect(t)
	request := runRequest("ui-new")
	request.New = true
	response, body := f.call(t, http.MethodPost, "/m-factory/run", f.token, request)
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d: %s", response.StatusCode, body)
	}
	created := decodeJob(t, body)
	if created.State != jobs.New {
		t.Fatalf("state = %s", created.State)
	}

	path := "/api/v1/tickets/" + created.ID
	response, body = f.call(t, http.MethodPatch, path, f.token, map[string]string{"prompt": "  "})
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty prompt: status = %d: %s", response.StatusCode, body)
	}
	response, body = f.call(t, http.MethodPatch, path, f.token, map[string]string{"prompt": "Retry uploads three times\n\nBack off between tries."})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("edit: status = %d: %s", response.StatusCode, body)
	}
	var edited tickets.Ticket
	if err := json.Unmarshal(body, &edited); err != nil {
		t.Fatal(err)
	}
	if edited.Title != "Retry uploads three times" || edited.State != tickets.StateNew {
		t.Fatalf("edited = %+v", edited)
	}

	response, body = f.call(t, http.MethodPost, path+"/rerun", f.token, nil)
	if response.StatusCode != http.StatusConflict {
		t.Fatalf("rerun of a new job: status = %d: %s", response.StatusCode, body)
	}
	response, body = f.call(t, http.MethodPost, path+"/start", f.token, nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("start: status = %d: %s", response.StatusCode, body)
	}
	ticket, err := f.store.Ticket(t.Context(), created.ID)
	if err != nil || ticket.State != tickets.StateWorking {
		t.Fatalf("ticket = %+v, err = %v", ticket, err)
	}
	response, body = f.call(t, http.MethodPost, path+"/start", f.token, nil)
	if response.StatusCode != http.StatusConflict {
		t.Fatalf("second start: status = %d: %s", response.StatusCode, body)
	}
	response, body = f.call(t, http.MethodPatch, path, f.token, map[string]string{"prompt": "Too late"})
	if response.StatusCode != http.StatusConflict {
		t.Fatalf("edit after start: status = %d: %s", response.StatusCode, body)
	}
}

func TestTheRunAPIEditsAndStartsANewJob(t *testing.T) {
	f := newFixture(t)
	f.connect(t)
	request := runRequest("api-new")
	request.New = true
	response, body := f.call(t, http.MethodPost, "/m-factory/run", f.token, request)
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d: %s", response.StatusCode, body)
	}
	path := "/m-factory/jobs/" + decodeJob(t, body).ID
	response, body = f.call(t, http.MethodPatch, path, f.token, map[string]string{"prompt": "Retry uploads"})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("edit: status = %d: %s", response.StatusCode, body)
	}
	if edited := decodeJob(t, body); edited.Title != "Retry uploads" || edited.State != jobs.New {
		t.Fatalf("edited = %+v", edited)
	}
	response, body = f.call(t, http.MethodPost, path+"/start", f.token, nil)
	if response.StatusCode != http.StatusOK || decodeJob(t, body).State != jobs.Queued {
		t.Fatalf("start: status = %d: %s", response.StatusCode, body)
	}
}
