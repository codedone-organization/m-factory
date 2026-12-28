package aichat

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codedone-organization/m-factory/shared/forge"
)

func TestSetWritableTogglesTheWholeCopy(t *testing.T) {
	root := filepath.Join(t.TempDir(), "copy")
	nested := filepath.Join(root, "src", "deep")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(nested, "file.go")
	if err := os.WriteFile(file, []byte("package x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := setWritable(root, false); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{root, nested, file} {
		if info, _ := os.Stat(path); info.Mode().Perm()&0o222 != 0 {
			t.Errorf("%s is still writable: %v", path, info.Mode())
		}
	}
	if os.Geteuid() != 0 {
		if err := os.WriteFile(file, []byte("changed"), 0o644); err == nil {
			t.Error("a file in a read-only copy was written")
		}
	}
	if err := setWritable(root, true); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("changed"), 0o644); err != nil {
		t.Errorf("a copy made writable again is not: %v", err)
	}
}

func TestLastLineHidesTheToken(t *testing.T) {
	got := lastLine("remote: hello\nfatal: could not read from https://x:secret-token@host/\n", "secret-token")
	if strings.Contains(got, "secret-token") || !strings.HasPrefix(got, "fatal:") {
		t.Errorf("lastLine = %q", got)
	}
}

func TestSyncReportsARepositoryItCannotCopy(t *testing.T) {
	host := httptest.NewServer(http.NotFoundHandler())
	defer host.Close()
	service := &Service{ReposDir: filepath.Join(t.TempDir(), "repos")}
	var events []Event
	available := service.sync(context.Background(), []Repository{
		{Name: "acme/app", Kind: forge.Gitea, URL: host.URL, Token: "t"},
		{Name: "acme/no-token", Kind: forge.Gitea, URL: host.URL},
	}, collect(&events))
	if len(available) != 0 {
		t.Errorf("available = %v, want none", available)
	}
	status := texts(events, "status")
	for _, want := range []string{"Could not copy acme/app", "Could not copy acme/no-token", "no GITEA_TOKEN"} {
		if !strings.Contains(status, want) {
			t.Errorf("status lacks %q: %s", want, status)
		}
	}
}

func TestSyncKeepsACopyItAlreadyHas(t *testing.T) {
	service := &Service{ReposDir: t.TempDir()}
	copyDir := filepath.Join(service.ReposDir, "acme", "app")
	if err := os.MkdirAll(filepath.Join(copyDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	service.lastSynced = map[string]time.Time{"acme/app": time.Now()}
	var events []Event
	available := service.sync(context.Background(), []Repository{{Name: "acme/app", Kind: forge.Gitea, URL: "http://127.0.0.1:1", Token: "t"}}, collect(&events))
	if len(available) != 1 || available[0] != "acme/app" || len(events) != 0 {
		t.Errorf("available = %v, events = %v; want the fresh copy, no work", available, events)
	}
}
