// Package integrations contains clients used by BDD scenarios.
package integrations

import (
	"bytes"
	"net/http"
	"testing"
)

// browse sends one request as the browser and fails unless it answers want.
func Browse(t *testing.T, baseURL string, browser *http.Client, method, path string, body []byte, want int) *http.Response {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), method, baseURL+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := browser.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != want {
		var answer bytes.Buffer
		_, _ = answer.ReadFrom(response.Body)
		_ = response.Body.Close()
		t.Fatalf("%s %s = %d (Location %q), want %d: %s", method, path, response.StatusCode, response.Header.Get("Location"), want, answer.Bytes())
	}
	return response
}

// inviteSecret is the one-time secret in the invite URL m-factory invite
// create prints: what follows its last #.
