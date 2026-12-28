package cli

import (
	"bytes"
	"slices"
	"strings"
	"testing"
)

func TestRootHelpGroupsCommands(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Execute(t.Context(), []string{"--help"}, strings.NewReader(""), &stdout, &stderr, "test")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr.String())
	}
	out := stdout.String()
	for _, heading := range []string{"Core Commands:", "Administration Commands:"} {
		if !strings.Contains(out, heading) {
			t.Fatalf("root --help missing group heading %q:\n%s", heading, out)
		}
	}
	// The pipeline step helpers are m-runner's.
	if strings.Contains(out, "Pipeline Step Helpers:") {
		t.Fatalf("root --help lists step helpers:\n%s", out)
	}
	var listed []string
	for _, command := range newRootCommand(&commandOptions{}).Commands() {
		if !command.Hidden {
			listed = append(listed, command.Name())
		}
	}
	slices.Sort(listed)
	if want := []string{"factory", "healthcheck", "init", "invite", "reload", "start", "token", "user", "version"}; !slices.Equal(listed, want) {
		t.Fatalf("commands = %v, want %v", listed, want)
	}
}

func TestInviteCreateValidatesTargetFlagsBeforeConfig(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{name: "neither flag", args: []string{"invite", "create"}},
		{name: "both flags", args: []string{"invite", "create", "--gitea", "alice", "--email", "alice@example.com"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := Execute(t.Context(), tc.args, strings.NewReader(""), &stdout, &stderr, "test")
			if code != 2 {
				t.Fatalf("exit code = %d, want 2 (stderr=%q)", code, stderr.String())
			}
			if !strings.Contains(stderr.String(), "specify exactly one of --gitea or --email") {
				t.Fatalf("stderr = %q, want clear flag validation error", stderr.String())
			}
		})
	}
}
