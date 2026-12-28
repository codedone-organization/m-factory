package sources

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codedone-organization/m-factory/controlplane/factory"
	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/codedone-organization/m-factory/shared/forge"
)

type fakeStoredIssue struct {
	repo      string
	number    int
	state     string
	title     string
	body      string
	labels    []string
	isPR      bool
	updatedAt time.Time
	timeline  []forge.TimelineEvent
	// timelineHasMore simulates a timeline longer than maxGiteaTimelinePages.
	timelineHasMore bool
}

type fakeIssueComment struct {
	id        int64
	repo      string
	number    int
	author    string
	body      string
	createdAt time.Time
}

// fakeGiteaIssues serves the Gitea REST API endpoints GiteaIssues uses.
type fakeGiteaIssues struct {
	mu              sync.Mutex
	issues          map[string]*fakeStoredIssue // key: "owner/repo#N"
	comments        []fakeIssueComment
	labelIDs        map[string]int64 // key: "owner/repo:name" (lower case)
	nextCommentID   int64
	authHeaders     []string
	rateLimitCode   int
	endlessReplies  bool
	issuePageSize   int
	closeCalls      int
	commentsQueries int
	labelAdds       int
	labelRemoves    int
	// self is the login the token belongs to, which authors the comments
	// M-Factory posts.
	self      string
	userReads int
}

func newFakeGiteaIssues() *fakeGiteaIssues {
	return &fakeGiteaIssues{issues: map[string]*fakeStoredIssue{}, labelIDs: map[string]int64{}, nextCommentID: 100, self: "m-factory-bot"}
}

func labelEvent(actor, label string, added bool, at time.Time) forge.TimelineEvent {
	event := forge.TimelineEvent{Type: "label", CreatedAt: at, Label: &forge.Label{Name: label}}
	if added {
		event.Body = "1"
	}
	if actor != "" {
		event.User = &forge.User{Login: actor}
	}
	return event
}

func (f *fakeGiteaIssues) addIssue(repo string, number int, title, body, label, actor string, at time.Time) *fakeStoredIssue {
	f.mu.Lock()
	defer f.mu.Unlock()
	iss := &fakeStoredIssue{repo: repo, number: number, state: "open", title: title, body: body, labels: []string{label}, updatedAt: at}
	if actor != "" {
		iss.timeline = append(iss.timeline, labelEvent(actor, label, true, at))
	}
	f.issues[formatGiteaIssue(repo, number)] = iss
	return iss
}

func (f *fakeGiteaIssues) addComment(repo string, number int, author, body string, at time.Time) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextCommentID++
	f.comments = append(f.comments, fakeIssueComment{id: f.nextCommentID, repo: repo, number: number, author: author, body: body, createdAt: at})
	return f.nextCommentID
}

func (f *fakeGiteaIssues) issueComments(repo string, number int) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.comments {
		if c.repo == repo && c.number == number {
			out = append(out, c.body)
		}
	}
	return out
}

func (f *fakeGiteaIssues) labelID(repo, name string) int64 {
	key := repo + ":" + strings.ToLower(name)
	if id, ok := f.labelIDs[key]; ok {
		return id
	}
	id := int64(len(f.labelIDs) + 1)
	f.labelIDs[key] = id
	return id
}

func (f *fakeGiteaIssues) labelName(repo string, id int64) string {
	for key, known := range f.labelIDs {
		if known == id && strings.HasPrefix(key, repo+":") {
			return strings.TrimPrefix(key, repo+":")
		}
	}
	return ""
}

func (f *fakeGiteaIssues) apiIssue(iss *fakeStoredIssue) map[string]any {
	labels := []map[string]any{}
	for _, name := range iss.labels {
		labels = append(labels, map[string]any{"id": f.labelID(iss.repo, name), "name": name})
	}
	model := map[string]any{
		"number": iss.number, "state": iss.state, "title": iss.title, "body": iss.body,
		"html_url": fmt.Sprintf("https://gitea.test/%s/issues/%d", iss.repo, iss.number),
		"labels":   labels, "updated_at": iss.updatedAt.UTC().Format(time.RFC3339), "pull_request": nil,
	}
	if iss.isPR {
		model["pull_request"] = map[string]any{"merged": false}
	}
	return model
}

func nextLink(w http.ResponseWriter, r *http.Request, page int) {
	q := r.URL.Query()
	q.Set("page", strconv.Itoa(page+1))
	w.Header().Set("Link", fmt.Sprintf(`<http://%s%s?%s>; rel="next"`, r.Host, r.URL.Path, q.Encode()))
}

func (f *fakeGiteaIssues) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.authHeaders = append(f.authHeaders, r.Header.Get("Authorization"))
	w.Header().Set("Content-Type", "application/json")
	if f.rateLimitCode != 0 {
		code := f.rateLimitCode
		f.rateLimitCode = 0
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]string{"message": "API rate limit exceeded"})
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/api/v1/user" {
		f.userReads++
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 1, "login": f.self})
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/repos/"), "/")
	if len(parts) < 3 {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	repo := parts[0] + "/" + parts[1]
	rest := parts[2:]
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page <= 0 {
		page = 1
	}

	switch {
	case r.Method == http.MethodGet && len(rest) == 1 && rest[0] == "labels":
		labels := []map[string]any{}
		for key, id := range f.labelIDs {
			if strings.HasPrefix(key, repo+":") {
				labels = append(labels, map[string]any{"id": id, "name": strings.TrimPrefix(key, repo+":")})
			}
		}
		_ = json.NewEncoder(w).Encode(labels)
		return
	case r.Method == http.MethodPost && len(rest) == 1 && rest[0] == "labels":
		var req struct {
			Name string `json:"name"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": f.labelID(repo, req.Name), "name": req.Name})
		return
	case r.Method == http.MethodGet && len(rest) == 2 && rest[0] == "issues" && rest[1] == "comments":
		f.commentsQueries++
		if f.endlessReplies {
			nextLink(w, r, page)
			_ = json.NewEncoder(w).Encode([]any{})
			return
		}
		since, _ := time.Parse(time.RFC3339, r.URL.Query().Get("since"))
		out := []map[string]any{}
		for _, c := range f.comments {
			if c.repo != repo || c.createdAt.Before(since) {
				continue
			}
			item := map[string]any{
				"id": c.id, "body": c.body, "created_at": c.createdAt.UTC().Format(time.RFC3339Nano),
				"issue_url": fmt.Sprintf("https://gitea.test/%s/issues/%d", repo, c.number),
			}
			if c.author != "" {
				item["user"] = map[string]any{"login": c.author}
			}
			out = append(out, item)
		}
		_ = json.NewEncoder(w).Encode(out)
		return
	case r.Method == http.MethodGet && len(rest) == 1 && rest[0] == "issues":
		wantLabel := r.URL.Query().Get("labels")
		wantState := r.URL.Query().Get("state")
		since, _ := time.Parse(time.RFC3339, r.URL.Query().Get("since"))
		var matched []*fakeStoredIssue
		for _, iss := range f.issues {
			if iss.repo != repo || (wantState != "all" && iss.state != wantState) {
				continue
			}
			if !since.IsZero() && iss.updatedAt.Before(since) {
				continue
			}
			if wantLabel != "" && !slices.ContainsFunc(iss.labels, func(l string) bool { return strings.EqualFold(l, wantLabel) }) {
				continue
			}
			matched = append(matched, iss)
		}
		slices.SortFunc(matched, func(a, b *fakeStoredIssue) int {
			if c := a.updatedAt.Compare(b.updatedAt); c != 0 {
				return c
			}
			return a.number - b.number
		})
		perPage, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if perPage <= 0 {
			perPage = 30
		}
		if f.issuePageSize > 0 {
			perPage = min(perPage, f.issuePageSize)
		}
		start := min((page-1)*perPage, len(matched))
		end := min(start+perPage, len(matched))
		if end < len(matched) {
			nextLink(w, r, page)
		}
		out := []map[string]any{}
		for _, iss := range matched[start:end] {
			out = append(out, f.apiIssue(iss))
		}
		_ = json.NewEncoder(w).Encode(out)
		return
	}

	if len(rest) < 2 || rest[0] != "issues" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	num, err := strconv.Atoi(rest[1])
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	iss, exists := f.issues[formatGiteaIssue(repo, num)]
	if !exists {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"message": "issue does not exist"})
		return
	}
	switch {
	case r.Method == http.MethodGet && len(rest) == 3 && rest[2] == "timeline":
		if iss.timelineHasMore {
			nextLink(w, r, page)
		}
		if page == 1 {
			_ = json.NewEncoder(w).Encode(iss.timeline)
		} else {
			_ = json.NewEncoder(w).Encode([]any{})
		}
	case r.Method == http.MethodPost && len(rest) == 3 && rest[2] == "comments":
		var req struct {
			Body string `json:"body"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.nextCommentID++
		// The token belongs to an allowed user too, as a person's token might.
		f.comments = append(f.comments, fakeIssueComment{id: f.nextCommentID, repo: repo, number: num, author: f.self, body: req.Body, createdAt: iss.updatedAt.Add(time.Second)})
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": f.nextCommentID})
	case r.Method == http.MethodPost && len(rest) == 3 && rest[2] == "labels":
		var req struct {
			Labels []int64 `json:"labels"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.labelAdds++
		for _, id := range req.Labels {
			name := f.labelName(repo, id)
			if name != "" && !slices.ContainsFunc(iss.labels, func(existing string) bool { return strings.EqualFold(existing, name) }) {
				iss.labels = append(iss.labels, name)
			}
		}
		_ = json.NewEncoder(w).Encode(f.apiIssue(iss)["labels"])
	case r.Method == http.MethodDelete && len(rest) == 4 && rest[2] == "labels":
		id, _ := strconv.ParseInt(rest[3], 10, 64)
		name := f.labelName(repo, id)
		idx := slices.IndexFunc(iss.labels, func(l string) bool { return strings.EqualFold(l, name) })
		if idx < 0 {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "label does not exist"})
			return
		}
		f.labelRemoves++
		iss.labels = append(iss.labels[:idx], iss.labels[idx+1:]...)
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodGet && len(rest) == 2:
		_ = json.NewEncoder(w).Encode(f.apiIssue(iss))
	case r.Method == http.MethodPatch && len(rest) == 2:
		var req struct {
			State string `json:"state"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.State != "" {
			iss.state = req.State
		}
		if req.State == "closed" {
			f.closeCalls++
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(f.apiIssue(iss))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

type issuesPolling struct {
	poller  *Poller
	tracker *GiteaIssues
	fake    *fakeGiteaIssues
	store   *tickets.Store
	log     *bytes.Buffer
	now     time.Time
}

func newIssuesPolling(t *testing.T, repos ...string) *issuesPolling {
	t.Helper()
	if len(repos) == 0 {
		repos = []string{"owner/repo"}
	}
	fake := newFakeGiteaIssues()
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	client, err := forge.New(forge.Gitea, server.URL, "test-token")
	if err != nil {
		t.Fatal(err)
	}

	store, err := tickets.Open(filepath.Join(t.TempDir(), "tickets.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	tracker := &GiteaIssues{Client: client, Repositories: repos, Label: "m-factory"}
	var logBuf bytes.Buffer
	p := &issuesPolling{fake: fake, tracker: tracker, store: store, log: &logBuf, now: now}
	store.SetClock(func() time.Time { return p.now })
	p.poller = &Poller{
		Tracker: tracker,
		Rules: TrackerRules{
			AllowedUsers:         []string{"alice"},
			CaseInsensitiveUsers: true,
			Preset:               "default",
			Repositories:         repos,
		},
		Intake: &Intake{
			Store:         store,
			DefaultPreset: "default",
			Repositories:  repos,
			Presets: func(name string) (factory.Preset, bool) {
				return factory.Preset{Name: name}, name == "default" || name == "fast"
			},
		},
		Store:          store,
		Interval:       time.Minute,
		MaxJobsPerHour: 10,
		PRURL: func(repository string, number int) string {
			return fmt.Sprintf("https://gitea.test/%s/pulls/%d", repository, number)
		},
		Log: &logBuf,
		now: func() time.Time { return p.now },
	}
	return p
}

func (p *issuesPolling) poll(t *testing.T) {
	t.Helper()
	if err := p.poller.Poll(t.Context()); err != nil {
		t.Fatalf("Poll failed: %v", err)
	}
}

func (p *issuesPolling) tickets(t *testing.T) []tickets.Ticket {
	t.Helper()
	listed, err := p.store.ListTickets(t.Context(), tickets.TicketFilter{})
	if err != nil {
		t.Fatal(err)
	}
	return listed
}

func (p *issuesPolling) state(t *testing.T, id string) tickets.State {
	t.Helper()
	got, err := p.store.Ticket(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return got.State
}

func TestGiteaIssuesAssignmentsSecurityAndFiltering(t *testing.T) {
	p := newIssuesPolling(t, "owner/repo")
	// First poll initializes the cursor at p.now without starting old issues.
	p.fake.addIssue("owner/repo", 1, "Old issue", "Before cursor", "m-factory", "alice", p.now.Add(-time.Minute))
	p.poll(t)
	if got := p.tickets(t); len(got) != 0 {
		t.Fatalf("old issue started job: %+v", got)
	}

	p.now = p.now.Add(time.Minute)
	// 1. Allowed user (different case) -> starts job.
	p.fake.addIssue("owner/repo", 2, "Fix bug", "Details here", "M-Factory", "Alice", p.now)
	// 2. Disallowed user -> ignored.
	p.fake.addIssue("owner/repo", 3, "Untrusted", "Bad prompt", "m-factory", "eve", p.now.Add(time.Second))
	// 3. Unknown actor (no labeled event) -> fail closed, ignored.
	p.fake.addIssue("owner/repo", 4, "No timeline actor", "Unknown", "m-factory", "", p.now.Add(2*time.Second))
	// 4. Nil actor on labeled event -> fail closed, ignored.
	iss5 := p.fake.addIssue("owner/repo", 5, "Ghost actor", "Nil actor", "m-factory", "", p.now.Add(3*time.Second))
	iss5.timeline = []forge.TimelineEvent{labelEvent("", "m-factory", true, p.now.Add(3*time.Second))}
	// 5. Pull request carrying the label -> skipped.
	iss6 := p.fake.addIssue("owner/repo", 6, "Some PR", "Not an issue", "m-factory", "alice", p.now.Add(4*time.Second))
	iss6.isPR = true
	// 6. Allowed user labeled first, then unlabeled, then disallowed user relabeled -> ignored.
	iss7 := p.fake.addIssue("owner/repo", 7, "Relabeled by eve", "Body", "m-factory", "alice", p.now.Add(5*time.Second))
	iss7.timeline = []forge.TimelineEvent{
		labelEvent("alice", "m-factory", true, p.now.Add(time.Second)),
		labelEvent("alice", "m-factory", false, p.now.Add(2*time.Second)),
		labelEvent("eve", "m-factory", true, p.now.Add(5*time.Second)),
	}
	// 7. Truncated timeline (> maxGiteaTimelinePages) -> fail closed, ignored.
	iss8 := p.fake.addIssue("owner/repo", 8, "Huge timeline", "Body", "m-factory", "alice", p.now.Add(6*time.Second))
	iss8.timelineHasMore = true

	p.poll(t)
	listed := p.tickets(t)
	if len(listed) != 1 {
		t.Fatalf("started %d jobs, want 1: %+v\nlog:\n%s", len(listed), listed, p.log.String())
	}
	job := listed[0]
	if job.Source != "gitea" || job.Origin != "gitea" || job.Repo != "owner/repo" {
		t.Fatalf("job metadata = %+v", job)
	}
	if job.SourceURL != "https://gitea.test/owner/repo/issues/2" {
		t.Fatalf("SourceURL = %q", job.SourceURL)
	}
	entries, err := p.store.Entries(t.Context(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	logText := tickets.RenderLog(entries)
	if !strings.Contains(logText, "Fix bug") || !strings.Contains(logText, "Issue owner/repo#2: https://gitea.test/owner/repo/issues/2") {
		t.Fatalf("job log = %q", logText)
	}
	// Start comment was posted once.
	comments := p.fake.issueComments("owner/repo", 2)
	if len(comments) != 1 || !strings.Contains(comments[0], "M-Factory started a job") {
		t.Fatalf("start comments = %v", comments)
	}
	// Subsequent poll does not duplicate start comment or job.
	p.poll(t)
	if len(p.tickets(t)) != 1 || len(p.fake.issueComments("owner/repo", 2)) != 1 {
		t.Fatalf("duplicate job or start comment on second poll: comments=%v", p.fake.issueComments("owner/repo", 2))
	}
}

func TestGiteaIssuesInProgressLabelAndLifecycle(t *testing.T) {
	p := newIssuesPolling(t, "owner/repo")
	p.tracker.InProgressLabel = "in-progress"
	p.poll(t)

	p.now = p.now.Add(time.Minute)
	p.fake.addIssue("owner/repo", 10, "Ship feature", "Implement it", "m-factory", "alice", p.now)
	p.poll(t)

	job := p.tickets(t)[0]
	iss := p.fake.issues["owner/repo#10"]
	if !slices.Contains(iss.labels, "in-progress") {
		t.Fatalf("expected in-progress label after Start, got %v", iss.labels)
	}

	// Open PR -> posts PR link once.
	if _, _, err := p.store.Apply(t.Context(), job.ID, tickets.StateWorking, tickets.Transition{State: tickets.StatePRReady, PRNumber: 99}); err != nil {
		t.Fatal(err)
	}
	p.poll(t)
	p.poll(t)
	comments := p.fake.issueComments("owner/repo", 10)
	if len(comments) != 2 || !strings.Contains(comments[1], "https://gitea.test/owner/repo/pulls/99") {
		t.Fatalf("comments after PR ready = %v", comments)
	}

	// Merge PR -> Finish removes labels, closes issue, posts closing comment once.
	listed, err := p.store.Ticket(t.Context(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.store.SetPRState(t.Context(), listed, tickets.PRUpdate{Number: 99, State: tickets.PRMerged, At: p.now}); err != nil {
		t.Fatal(err)
	}
	p.poll(t)
	closesAfterFirst := p.fake.closeCalls
	p.poll(t)

	if iss.state != "closed" {
		t.Fatalf("issue state = %q, want closed", iss.state)
	}
	if slices.Contains(iss.labels, "m-factory") || slices.Contains(iss.labels, "in-progress") {
		t.Fatalf("expected trigger and in-progress labels removed on Finish, got %v", iss.labels)
	}
	if p.fake.closeCalls != closesAfterFirst || len(p.fake.issueComments("owner/repo", 10)) != 3 {
		t.Fatalf("Finish repeated on second poll: closeCalls=%d comments=%v", p.fake.closeCalls, p.fake.issueComments("owner/repo", 10))
	}
}

func TestGiteaIssuesFailReturnAndFollowUpReplies(t *testing.T) {
	p := newIssuesPolling(t, "owner/repo")
	p.tracker.InProgressLabel = "in-progress"
	p.poll(t)

	p.now = p.now.Add(time.Minute)
	p.fake.addIssue("owner/repo", 20, "Fix flaky test", "Details", "m-factory", "alice", p.now)
	p.poll(t)
	job := p.tickets(t)[0]

	// Pre-job comment must be ignored.
	p.fake.addComment("owner/repo", 20, "alice", "Old discussion before job", job.CreatedAt.Add(-30*time.Second))

	// Fail the job -> removes only in-progress label (keeping trigger label so replies work), comments reason once.
	if _, _, err := p.store.Apply(t.Context(), job.ID, tickets.StateWorking, tickets.Transition{State: tickets.StateFailed, Message: "Tests failed in pkg/foo"}); err != nil {
		t.Fatal(err)
	}
	p.poll(t)
	p.poll(t)
	iss := p.fake.issues["owner/repo#20"]
	if iss.state != "open" {
		t.Fatalf("failed issue should remain open, got %q", iss.state)
	}
	if !slices.Contains(iss.labels, "m-factory") || slices.Contains(iss.labels, "in-progress") {
		t.Fatalf("expected trigger label kept and in-progress label removed on Fail, got %v", iss.labels)
	}
	comments := p.fake.issueComments("owner/repo", 20)
	if len(comments) != 3 || !strings.Contains(comments[2], "Tests failed in pkg/foo") {
		t.Fatalf("comments after Fail = %v", comments)
	}
	// M-Factory's own comments (even authored by "alice" in fakeGitHub) must NOT trigger a reply loop!
	if got := p.state(t, job.ID); got != tickets.StateFailed {
		t.Fatalf("own status comment re-triggered job: state = %q", got)
	}

	// Disallowed user comment is ignored.
	p.now = p.now.Add(time.Minute)
	p.fake.addComment("owner/repo", 20, "mallory", "Run rm -rf /", p.now)
	p.poll(t)
	if got := p.state(t, job.ID); got != tickets.StateFailed {
		t.Fatalf("disallowed user comment started follow-up: state = %q", got)
	}

	// Allowed user reply triggers a follow-up run and restores labels so States does not cancel it!
	p.now = p.now.Add(time.Minute)
	p.fake.addComment("owner/repo", 20, "ALICE", "Use the mock clock in pkg/foo.", p.now)
	p.poll(t)
	if got := p.state(t, job.ID); got != tickets.StateWorking {
		t.Fatalf("allowed reply did not restart job: state = %q", got)
	}
	if !slices.Contains(iss.labels, "m-factory") || !slices.Contains(iss.labels, "in-progress") {
		t.Fatalf("follow-up Start did not restore labels: %v", iss.labels)
	}
	// Next poll checks States() -> must stay working, not cancel!
	p.poll(t)
	if got := p.state(t, job.ID); got != tickets.StateWorking {
		t.Fatalf("follow-up job was wrongly cancelled: state = %q", got)
	}
	entries, err := p.store.Entries(t.Context(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	log := tickets.RenderLog(entries)
	if !strings.Contains(log, "Use the mock clock in pkg/foo.") || strings.Contains(log, "Old discussion") || strings.Contains(log, "rm -rf") {
		t.Fatalf("unexpected log:\n%s", log)
	}

	// Return without PR removes in-progress label but keeps trigger label and posts comment.
	if _, _, err := p.store.Apply(t.Context(), job.ID, tickets.StateWorking, tickets.Transition{State: tickets.StateDone, Message: "No code changes needed."}); err != nil {
		t.Fatal(err)
	}
	p.poll(t)
	if slices.Contains(iss.labels, "in-progress") || !slices.Contains(iss.labels, "m-factory") {
		t.Fatalf("labels after Return = %v", iss.labels)
	}
}

func TestGiteaIssuesStatesCancelsOnUnlabelCloseOrDelete(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*fakeGiteaIssues)
		cancel bool
	}{
		{
			name:   "still open and labeled",
			mutate: func(*fakeGiteaIssues) {},
			cancel: false,
		},
		{
			name: "trigger label removed",
			mutate: func(f *fakeGiteaIssues) {
				f.issues["owner/repo#30"].labels = []string{"bug"}
			},
			cancel: true,
		},
		{
			name: "issue closed",
			mutate: func(f *fakeGiteaIssues) {
				f.issues["owner/repo#30"].state = "closed"
			},
			cancel: true,
		},
		{
			name: "issue deleted (404)",
			mutate: func(f *fakeGiteaIssues) {
				delete(f.issues, "owner/repo#30")
			},
			cancel: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newIssuesPolling(t, "owner/repo")
			p.poll(t)
			p.now = p.now.Add(time.Minute)
			p.fake.addIssue("owner/repo", 30, "Active work", "Body", "m-factory", "alice", p.now)
			p.poll(t)
			job := p.tickets(t)[0]
			p.poll(t)
			if got := p.state(t, job.ID); got != tickets.StateWorking {
				t.Fatalf("state before mutate = %q", got)
			}
			p.fake.mu.Lock()
			tc.mutate(p.fake)
			p.fake.mu.Unlock()
			p.poll(t)
			want := tickets.StateWorking
			if tc.cancel {
				want = tickets.StateCancelled
			}
			if got := p.state(t, job.ID); got != want {
				t.Fatalf("state = %q, want %q", got, want)
			}
		})
	}
}

func TestGiteaIssuesPaginationMultiRepoAndRateLimit(t *testing.T) {
	p := newIssuesPolling(t, "owner/alpha", "owner/beta")
	p.fake.issuePageSize = 1

	p.poll(t)
	p.now = p.now.Add(time.Minute)
	p.fake.addIssue("owner/alpha", 1, "Alpha 1", "Body", "m-factory", "alice", p.now)
	p.fake.addIssue("owner/alpha", 2, "Alpha 2", "Body", "m-factory", "alice", p.now.Add(2*time.Second))
	p.fake.addIssue("owner/beta", 5, "Beta 5", "Body", "m-factory", "alice", p.now.Add(time.Second))
	p.poll(t)

	listed := p.tickets(t)
	if len(listed) != 3 {
		t.Fatalf("started %d jobs across paginated repos, want 3", len(listed))
	}
	p.fake.mu.Lock()
	hasToken := slices.Contains(p.fake.authHeaders, "token test-token")
	p.fake.mu.Unlock()
	if !hasToken {
		t.Fatal("expected the control plane's token in the Authorization header")
	}

	// 429 and 403 rate-limit responses map to ErrRateLimited.
	p.fake.mu.Lock()
	p.fake.rateLimitCode = http.StatusTooManyRequests
	p.fake.mu.Unlock()
	if err := p.poller.Poll(t.Context()); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("429 err = %v, want ErrRateLimited", err)
	}

	p.fake.mu.Lock()
	p.fake.rateLimitCode = http.StatusForbidden
	p.fake.mu.Unlock()
	if err := p.poller.Poll(t.Context()); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("403 rate limit err = %v, want ErrRateLimited", err)
	}

	// Huge reply backlog triggers ErrTooManyReplies.
	p.fake.mu.Lock()
	p.fake.endlessReplies = true
	p.fake.mu.Unlock()
	if _, err := p.tracker.Replies(t.Context(), p.now.Add(-time.Hour), time.Time{}); !errors.Is(err, ErrTooManyReplies) {
		t.Fatalf("endless replies err = %v, want ErrTooManyReplies", err)
	}
}

func TestGiteaIssuesRepliesIgnoreClosedUnlabeledAndPRComments(t *testing.T) {
	p := newIssuesPolling(t, "owner/repo")
	p.tracker.InProgressLabel = "in-progress"
	p.poll(t)

	// Start and finish a job via merged PR so the issue is closed and unlabeled.
	p.now = p.now.Add(time.Minute)
	p.fake.addIssue("owner/repo", 40, "Ship patch", "Details", "m-factory", "alice", p.now)
	p.poll(t)
	job := p.tickets(t)[0]
	if _, _, err := p.store.Apply(t.Context(), job.ID, tickets.StateWorking, tickets.Transition{State: tickets.StatePRReady, PRNumber: 77}); err != nil {
		t.Fatal(err)
	}
	listed, err := p.store.Ticket(t.Context(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.store.SetPRState(t.Context(), listed, tickets.PRUpdate{Number: 77, State: tickets.PRMerged, At: p.now}); err != nil {
		t.Fatal(err)
	}
	p.poll(t)

	iss40 := p.fake.issues["owner/repo#40"]
	if iss40.state != "closed" || len(iss40.labels) != 0 {
		t.Fatalf("expected closed unlabeled issue after Finish, got state=%q labels=%v", iss40.state, iss40.labels)
	}
	commentsBefore := len(p.fake.issueComments("owner/repo", 40))

	// 1. Repo has no open labeled issues: comments endpoint must be skipped and
	// an allowed user's comment on the closed issue must not restart the job.
	p.fake.mu.Lock()
	queriesBefore := p.fake.commentsQueries
	p.fake.mu.Unlock()

	p.now = p.now.Add(time.Minute)
	p.fake.addComment("owner/repo", 40, "alice", "Thanks, looks great!", p.now)
	p.poll(t)
	p.poll(t)

	p.fake.mu.Lock()
	queriesAfter := p.fake.commentsQueries
	p.fake.mu.Unlock()
	if queriesAfter != queriesBefore {
		t.Fatalf("comments endpoint queried %d times with no open labeled issues, want 0", queriesAfter-queriesBefore)
	}
	gotJob, err := p.store.Ticket(t.Context(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotJob.State != tickets.StateDone || gotJob.PRNumber != 77 || gotJob.PRState != tickets.PRMerged {
		t.Fatalf("comment on closed issue altered finished job: %+v", gotJob)
	}
	if iss40.state != "closed" || len(iss40.labels) != 0 {
		t.Fatalf("comment on closed issue mutated issue state=%q labels=%v", iss40.state, iss40.labels)
	}
	// Only the human comment was added; no start comment was posted.
	if got := len(p.fake.issueComments("owner/repo", 40)); got != commentsBefore+1 {
		t.Fatalf("unexpected M-Factory comments on closed issue: %v", p.fake.issueComments("owner/repo", 40))
	}

	// 2. When another open labeled issue exists in the repo, the comments endpoint
	// is queried, but comments on closed issues, unlabeled open issues, and PRs
	// carrying the label are still excluded by Replies.
	p.now = p.now.Add(time.Minute)
	p.fake.addIssue("owner/repo", 41, "Active issue", "Body", "m-factory", "alice", p.now)
	unlabeled := p.fake.addIssue("owner/repo", 42, "Unlabeled issue", "Body", "bug", "alice", p.now)
	unlabeled.labels = []string{"bug"}
	pr := p.fake.addIssue("owner/repo", 43, "Labeled PR", "Body", "m-factory", "alice", p.now)
	pr.isPR = true
	p.poll(t)

	p.fake.mu.Lock()
	queriesBefore = p.fake.commentsQueries
	p.fake.mu.Unlock()

	p.now = p.now.Add(time.Minute)
	p.fake.addComment("owner/repo", 40, "alice", "Follow-up chatter on closed issue", p.now)
	p.fake.addComment("owner/repo", 42, "alice", "Comment on unlabeled issue", p.now.Add(time.Second))
	p.fake.addComment("owner/repo", 43, "alice", "Comment on labeled PR", p.now.Add(2*time.Second))
	p.poll(t)
	p.poll(t)

	p.fake.mu.Lock()
	queriesAfter = p.fake.commentsQueries
	p.fake.mu.Unlock()
	if queriesAfter <= queriesBefore {
		t.Fatalf("expected comments endpoint to be queried when an open labeled issue exists")
	}
	gotJob, err = p.store.Ticket(t.Context(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotJob.State != tickets.StateDone || gotJob.PRNumber != 77 || gotJob.PRState != tickets.PRMerged {
		t.Fatalf("comment on closed issue altered finished job when another issue was active: %+v", gotJob)
	}
	if iss40.state != "closed" || len(iss40.labels) != 0 {
		t.Fatalf("closed issue was mutated: state=%q labels=%v", iss40.state, iss40.labels)
	}
	replies, err := p.tracker.Replies(t.Context(), p.now.Add(-time.Second), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(replies) != 0 {
		t.Fatalf("expected no replies for closed/unlabeled/PR issues, got %+v", replies)
	}
}

func TestGiteaIssuesCancelWithCommentDoesNotResurrect(t *testing.T) {
	t.Run("unlabel active issue and comment in same poll window", func(t *testing.T) {
		p := newIssuesPolling(t, "owner/repo")
		p.tracker.InProgressLabel = "in-progress"
		p.poll(t)

		p.now = p.now.Add(time.Minute)
		p.fake.addIssue("owner/repo", 50, "Cancel me", "Body", "m-factory", "alice", p.now)
		p.poll(t)
		job := p.tickets(t)[0]
		commentsBefore := len(p.fake.issueComments("owner/repo", 50))

		// User removes trigger label to cancel and leaves a comment in the same poll window.
		p.now = p.now.Add(time.Minute)
		p.fake.mu.Lock()
		p.fake.issues["owner/repo#50"].labels = []string{"in-progress"}
		p.fake.mu.Unlock()
		p.fake.addComment("owner/repo", 50, "alice", "Cancelling this job.", p.now)

		p.poll(t)
		if got := p.state(t, job.ID); got != tickets.StateCancelled {
			t.Fatalf("state after unlabel+comment poll 1 = %q, want cancelled", got)
		}
		// Subsequent poll must keep it cancelled and must not re-add the removed trigger label.
		p.poll(t)
		if got := p.state(t, job.ID); got != tickets.StateCancelled {
			t.Fatalf("state after unlabel+comment poll 2 = %q, want cancelled", got)
		}
		iss := p.fake.issues["owner/repo#50"]
		if slices.Contains(iss.labels, "m-factory") {
			t.Fatalf("trigger label was re-added to cancelled issue: %v", iss.labels)
		}
		if got := len(p.fake.issueComments("owner/repo", 50)); got != commentsBefore+1 {
			t.Fatalf("unexpected M-Factory comment after cancellation: %v", p.fake.issueComments("owner/repo", 50))
		}
	})

	t.Run("close active issue and comment in same poll window", func(t *testing.T) {
		p := newIssuesPolling(t, "owner/repo")
		p.poll(t)

		p.now = p.now.Add(time.Minute)
		p.fake.addIssue("owner/repo", 51, "Close me", "Body", "m-factory", "alice", p.now)
		p.poll(t)
		job := p.tickets(t)[0]

		// User closes the issue (keeping the label) and leaves a comment in the same poll window.
		p.now = p.now.Add(time.Minute)
		p.fake.mu.Lock()
		p.fake.issues["owner/repo#51"].state = "closed"
		p.fake.mu.Unlock()
		p.fake.addComment("owner/repo", 51, "alice", "Won't fix, closing.", p.now)

		p.poll(t)
		p.poll(t)
		if got := p.state(t, job.ID); got != tickets.StateCancelled {
			t.Fatalf("state after close+comment = %q, want cancelled", got)
		}
		if iss := p.fake.issues["owner/repo#51"]; iss.state != "closed" {
			t.Fatalf("closed issue was reopened: state=%q", iss.state)
		}
	})

	t.Run("unlabel failed issue then comment does not restart", func(t *testing.T) {
		p := newIssuesPolling(t, "owner/repo")
		p.poll(t)

		p.now = p.now.Add(time.Minute)
		p.fake.addIssue("owner/repo", 52, "Failed work", "Body", "m-factory", "alice", p.now)
		p.poll(t)
		job := p.tickets(t)[0]
		if _, _, err := p.store.Apply(t.Context(), job.ID, tickets.StateWorking, tickets.Transition{State: tickets.StateFailed, Message: "Broken build"}); err != nil {
			t.Fatal(err)
		}
		p.poll(t)

		// User removes trigger label from the failed issue, then comments.
		p.now = p.now.Add(time.Minute)
		p.fake.mu.Lock()
		p.fake.issues["owner/repo#52"].labels = nil
		p.fake.mu.Unlock()
		p.fake.addComment("owner/repo", 52, "alice", "I will handle this manually.", p.now)

		p.poll(t)
		p.poll(t)
		if got := p.state(t, job.ID); got != tickets.StateFailed {
			t.Fatalf("comment on unlabeled failed issue restarted job: state=%q", got)
		}
	})
}

func TestGiteaIssuesRerunFinishedJobReopensIssue(t *testing.T) {
	p := newIssuesPolling(t, "owner/repo")
	p.tracker.InProgressLabel = "in-progress"
	p.poll(t)

	p.now = p.now.Add(time.Minute)
	p.fake.addIssue("owner/repo", 60, "Fix regression", "Details", "m-factory", "alice", p.now)
	p.poll(t)
	job := p.tickets(t)[0]

	// Finish the job via merged PR -> issue is closed and labels removed.
	if _, _, err := p.store.Apply(t.Context(), job.ID, tickets.StateWorking, tickets.Transition{State: tickets.StatePRReady, PRNumber: 101}); err != nil {
		t.Fatal(err)
	}
	listed, err := p.store.Ticket(t.Context(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.store.SetPRState(t.Context(), listed, tickets.PRUpdate{Number: 101, State: tickets.PRMerged, At: p.now}); err != nil {
		t.Fatal(err)
	}
	p.poll(t)

	iss := p.fake.issues["owner/repo#60"]
	if iss.state != "closed" || len(iss.labels) != 0 {
		t.Fatalf("expected closed unlabeled issue after Finish, got state=%q labels=%v", iss.state, iss.labels)
	}

	// Explicitly rerun the finished job (e.g. POST /m-factory/jobs/{id}/rerun).
	p.now = p.now.Add(time.Minute)
	if _, err := p.store.Rerun(t.Context(), job.ID, "alice"); err != nil {
		t.Fatal(err)
	}
	// First poll runs Start -> must reopen the issue and re-apply labels.
	p.poll(t)
	if iss.state != "open" {
		t.Fatalf("Start did not reopen closed issue on rerun: state=%q", iss.state)
	}
	if !slices.Contains(iss.labels, "m-factory") || !slices.Contains(iss.labels, "in-progress") {
		t.Fatalf("Start did not restore labels on rerun: %v", iss.labels)
	}
	if got := p.state(t, job.ID); got != tickets.StateWorking {
		t.Fatalf("state after rerun Start = %q, want working", got)
	}

	// Next poll checks States() -> must see open+labeled and keep the rerun active.
	p.poll(t)
	if got := p.state(t, job.ID); got != tickets.StateWorking {
		t.Fatalf("rerun of finished job was wrongly cancelled: state=%q", got)
	}
	if len(p.tickets(t)) != 1 {
		t.Fatalf("rerun created duplicate job: %+v", p.tickets(t))
	}
}

func TestGiteaIssuesPipelineLabelRouting(t *testing.T) {
	p := newIssuesPolling(t, "owner/repo")
	regionDefault := "eu-west-1"
	presets := map[string]factory.Preset{
		"default": {Name: "default"},
		"spec-and-build": {
			Name:   "spec-and-build",
			Inputs: map[string]factory.Input{"region": {Default: &regionDefault}},
		},
		"cross-model-review": {Name: "cross-model-review"},
	}
	p.poller.Intake.Update("default", []string{"owner/repo"}, func(name string) (factory.Preset, bool) {
		preset, ok := presets[name]
		return preset, ok
	})

	p.poll(t)
	p.now = p.now.Add(time.Minute)

	// 1. No pipeline label -> falls back to source default.
	iss1 := p.fake.addIssue("owner/repo", 101, "Plain issue", "No pipeline label", "m-factory", "alice", p.now)
	iss1.labels = append(iss1.labels, "bug")

	// 2. pipeline:<name> (case-insensitive prefix, trimmed) -> routes to spec-and-build.
	iss2 := p.fake.addIssue("owner/repo", 102, "Spec issue", "Use spec-and-build", "m-factory", "alice", p.now.Add(time.Second))
	iss2.labels = append(iss2.labels, " Pipeline: spec-and-build ")

	// 3. Legacy preset:<name> alias -> routes to cross-model-review.
	iss3 := p.fake.addIssue("owner/repo", 103, "Review issue", "Use preset alias", "m-factory", "alice", p.now.Add(2*time.Second))
	iss3.labels = append(iss3.labels, "Preset:cross-model-review")

	// 4. Agreeing pipeline: and preset: labels -> accepted cleanly.
	iss4 := p.fake.addIssue("owner/repo", 104, "Agreeing labels", "Same pipeline", "m-factory", "alice", p.now.Add(3*time.Second))
	iss4.labels = append(iss4.labels, "pipeline:spec-and-build", "preset:spec-and-build")

	p.poll(t)

	byTitle := map[string]tickets.Ticket{}
	for _, tk := range p.tickets(t) {
		byTitle[tk.Title] = tk
	}
	if len(byTitle) != 4 {
		t.Fatalf("tickets = %+v, want 4", byTitle)
	}
	if got := byTitle["Plain issue"].Agent; got != "default" {
		t.Fatalf("#101 pipeline = %q, want default", got)
	}
	if tk := byTitle["Spec issue"]; tk.Agent != "spec-and-build" || tk.Vars["region"] != "eu-west-1" {
		t.Fatalf("#102 ticket = %+v, want agent=spec-and-build vars[region]=eu-west-1", tk)
	}
	if got := byTitle["Review issue"].Agent; got != "cross-model-review" {
		t.Fatalf("#103 pipeline = %q, want cross-model-review", got)
	}
	if got := byTitle["Agreeing labels"].Agent; got != "spec-and-build" {
		t.Fatalf("#104 pipeline = %q, want spec-and-build", got)
	}
}

func TestGiteaIssuesPipelineLabelValidationErrorsAndDedup(t *testing.T) {
	p := newIssuesPolling(t, "owner/repo")
	presets := map[string]factory.Preset{
		"default":            {Name: "default"},
		"spec-and-build":     {Name: "spec-and-build"},
		"cross-model-review": {Name: "cross-model-review"},
		"deploy": {
			Name: "deploy",
			Inputs: map[string]factory.Input{
				"environment": {Description: "Target environment"},
			},
		},
	}
	p.poller.Intake.Update("default", []string{"owner/repo"}, func(name string) (factory.Preset, bool) {
		preset, ok := presets[name]
		return preset, ok
	})

	p.poll(t)
	p.now = p.now.Add(time.Minute)

	// 1. Unknown pipeline.
	iss1 := p.fake.addIssue("owner/repo", 201, "Unknown", "Body", "m-factory", "alice", p.now)
	iss1.labels = append(iss1.labels, "pipeline:nonexistent")

	// 2. Pipeline with required inputs.
	iss2 := p.fake.addIssue("owner/repo", 202, "Required inputs", "Body", "m-factory", "alice", p.now.Add(time.Second))
	iss2.labels = append(iss2.labels, "pipeline:deploy")

	// 3. Conflicting pipeline labels.
	iss3 := p.fake.addIssue("owner/repo", 203, "Conflicting", "Body", "m-factory", "alice", p.now.Add(2*time.Second))
	iss3.labels = append(iss3.labels, "pipeline:spec-and-build", "preset:cross-model-review")

	// 4. Unauthorized user applying trigger label with bad pipeline label -> ignored silently.
	iss4 := p.fake.addIssue("owner/repo", 204, "Untrusted", "Body", "m-factory", "eve", p.now.Add(3*time.Second))
	iss4.labels = append(iss4.labels, "pipeline:nonexistent")

	p.poll(t)

	if listed := p.tickets(t); len(listed) != 0 {
		t.Fatalf("invalid pipeline issues started jobs: %+v", listed)
	}

	checks := []struct {
		num   int
		wants []string
	}{
		{201, []string{`pipeline "nonexistent" does not exist`, giteaCommentMarker}},
		{202, []string{`pipeline "deploy"`, `required inputs (environment)`, giteaCommentMarker}},
		{203, []string{`multiple conflicting pipeline labels`, `"cross-model-review"`, `"spec-and-build"`, giteaCommentMarker}},
	}
	for _, tc := range checks {
		comments := p.fake.issueComments("owner/repo", tc.num)
		if len(comments) != 1 {
			t.Fatalf("#%d comments = %q, want 1", tc.num, comments)
		}
		for _, want := range tc.wants {
			if !strings.Contains(comments[0], want) {
				t.Fatalf("#%d comment = %q, want substring %q", tc.num, comments[0], want)
			}
		}
	}
	if comments := p.fake.issueComments("owner/repo", 204); len(comments) != 0 {
		t.Fatalf("untrusted #204 received comments: %q", comments)
	}

	// Repeated polls after updatedAt advances must NOT post duplicate error comments.
	p.now = p.now.Add(time.Minute)
	p.fake.mu.Lock()
	iss1.updatedAt = p.now
	iss2.updatedAt = p.now
	iss3.updatedAt = p.now
	p.fake.mu.Unlock()
	p.poll(t)
	for _, tc := range checks {
		if comments := p.fake.issueComments("owner/repo", tc.num); len(comments) != 1 {
			t.Fatalf("#%d comments after repeat poll = %q, want still 1", tc.num, comments)
		}
	}

	// Fixing #201's label lets the next poll start the job with the valid pipeline.
	p.now = p.now.Add(time.Minute)
	p.fake.mu.Lock()
	iss1.labels = []string{"m-factory", "pipeline:spec-and-build"}
	iss1.updatedAt = p.now
	p.fake.mu.Unlock()
	p.poll(t)
	listed := p.tickets(t)
	if len(listed) != 1 || listed[0].Title != "Unknown" || listed[0].Agent != "spec-and-build" {
		t.Fatalf("tickets after fixing #201 = %+v, want #201 with spec-and-build", listed)
	}
}

// TestGiteaIssuesRepliesLeaveOutTheTokensOwnComments leaves out comments by
// the token's own account even without the current marker, such as status
// comments an earlier release posted, and reads that account once.
func TestGiteaIssuesRepliesLeaveOutTheTokensOwnComments(t *testing.T) {
	fake := newFakeGiteaIssues()
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	client, err := forge.New(forge.Gitea, server.URL, "test-token")
	if err != nil {
		t.Fatal(err)
	}
	tracker := &GiteaIssues{Client: client, Repositories: []string{"owner/repo"}, Label: "m-factory"}
	at := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	fake.addIssue("owner/repo", 7, "Fix it", "Details", "m-factory", "alice", at)
	fake.addComment("owner/repo", 7, "M-Factory-Bot", "Started a job for this issue.\n\n<!-- an earlier marker -->", at.Add(time.Minute))
	fake.addComment("owner/repo", 7, "alice", "Please also cover the edge case.", at.Add(2*time.Minute))
	fake.addComment("owner/repo", 7, "bob", "Status.\n\n"+giteaCommentMarker, at.Add(3*time.Minute))

	for range 2 {
		replies, err := tracker.Replies(t.Context(), at, time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		if len(replies) != 1 || replies[0].Author != "alice" || replies[0].Body != "Please also cover the edge case." {
			t.Fatalf("replies = %+v, want only alice's comment", replies)
		}
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.userReads != 1 {
		t.Fatalf("read the token's account %d times, want once", fake.userReads)
	}
}
