package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/codedone-organization/m-factory/controlplane/factory"
	"github.com/codedone-organization/m-factory/shared/protocol"
)

// usageFactory has one pipeline for jobs, one for automations and one for both.
func usageFactory() *factory.Factory {
	steps := []protocol.Step{{Name: "work", Run: "true"}}
	return &factory.Factory{
		Presets: map[string]factory.Preset{
			"jobs":  {Name: "jobs", Description: "Jobs.", Usage: []string{factory.UsageJob}, Steps: steps},
			"auto":  {Name: "auto", Description: "Automations.", Usage: []string{factory.UsageAutomation}, Steps: steps},
			"loose": {Name: "loose", Description: "Both.", Steps: steps},
		},
		Files: map[string]string{},
	}
}

func (f *fixture) useUsageFactory() {
	fac := usageFactory()
	f.server.factory = fac
	f.server.presets = presetViews(fac)
	f.server.engine.Factory = fac
	f.server.intake.Update("jobs", []string{"owner/repo"}, fac.Preset)
}

func TestPipelineUsageLimitsJobsAndAutomations(t *testing.T) {
	f := newFixture(t)
	f.useUsageFactory()

	// The pipeline list says what each pipeline is for.
	resp, body := f.call(t, http.MethodGet, "/api/v1/pipelines", f.token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET pipelines status = %d: %s", resp.StatusCode, body)
	}
	var listed struct {
		Pipelines []presetView `json:"pipelines"`
	}
	if err := json.Unmarshal(body, &listed); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, pipeline := range listed.Pipelines {
		got[pipeline.Name] = strings.Join(pipeline.Usage, ",")
	}
	if got["jobs"] != "job" || got["auto"] != "automation" || got["loose"] != "job,automation" {
		t.Fatalf("usage by pipeline = %v", got)
	}

	// A job cannot start on an automation pipeline, by any route.
	for _, route := range []struct {
		path string
		body map[string]any
	}{
		{"/m-factory/run", map[string]any{"key": "u1", "pipeline": "auto", "vars": map[string]string{"repo": "owner/repo"}, "prompt": "Do it"}},
		{"/api/v1/tickets", map[string]any{"request_id": "u2", "repo": "owner/repo", "pipeline": "auto", "title": "T", "body": "B"}},
	} {
		resp, body := f.call(t, http.MethodPost, route.path, f.token, route.body)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "not for jobs") {
			t.Fatalf("POST %s status = %d: %s", route.path, resp.StatusCode, body)
		}
	}
	if resp, body := f.call(t, http.MethodPost, "/m-factory/run", f.token, map[string]any{"key": "u3", "pipeline": "jobs", "vars": map[string]string{"repo": "owner/repo"}, "prompt": "Do it"}); resp.StatusCode != http.StatusCreated {
		t.Fatalf("a job on a job pipeline status = %d: %s", resp.StatusCode, body)
	}

	// An automation cannot use a job pipeline, on create, update or run-now override.
	resp, body = f.call(t, http.MethodPost, "/api/v1/automations", f.token, map[string]any{"name": "bad", "repo": "owner/repo", "pipeline": "jobs", "prompt": "Check."})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "not for automations") {
		t.Fatalf("POST automation on a job pipeline status = %d: %s", resp.StatusCode, body)
	}
	resp, body = f.call(t, http.MethodPost, "/api/v1/automations", f.token, map[string]any{"name": "nightly", "repo": "owner/repo", "pipeline": "auto", "prompt": "Check."})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST automation on an automation pipeline status = %d: %s", resp.StatusCode, body)
	}
	resp, body = f.call(t, http.MethodPut, "/api/v1/automations/nightly", f.token, map[string]any{"repo": "owner/repo", "pipeline": "jobs", "prompt": "Check."})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "not for automations") {
		t.Fatalf("PUT automation to a job pipeline status = %d: %s", resp.StatusCode, body)
	}
	resp, body = f.call(t, http.MethodPost, "/api/v1/automations/nightly/run", f.token, map[string]any{"pipeline": "jobs"})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "not for automations") {
		t.Fatalf("run automation on a job pipeline status = %d: %s", resp.StatusCode, body)
	}
}
