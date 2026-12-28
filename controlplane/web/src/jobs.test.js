import assert from "node:assert/strict";
import test from "node:test";
import { archiveNote, archivePath, boardDoneLimit, boardOf, failureReason, filterJobs, formatDuration, gateAnswers, gateQuestions, isFinished, isWaitingForCI, linkParts, listPageSize, jobState, mergeGate, mergeGateDecision, mergeGateRisk, newestFirst, noPullRequest, orderSources, paginationOf, prChip, prLink, prState, prSummary, quickCounts, runningJobs, runningTickets, sourceLabel, sourceLink, sourceLinkText, sourcesOf, stateLabels, ticketsPath } from "./jobs.js";
import { setGiteaURL } from "./jobs.js";

setGiteaURL("https://gitea.test");

test("ticket states read as the UI's job states, keeping waiting and pr_ready distinct from done", () => {
  assert.equal(jobState({ state: "working" }), "queued");
  assert.equal(jobState({ state: "working" }, true), "running");
  assert.equal(jobState({ state: "waiting" }), "waiting");
  assert.equal(jobState({ state: "waiting" }, true), "waiting");
  assert.equal(jobState({ state: "pr_ready" }), "needs_review");
  assert.equal(jobState({ state: "pr_ready", shipping: '{"since":"2026-11-27T15:00:00Z","head":"abc"}' }), "waiting_for_ci");
  assert.equal(jobState({ state: "pr_ready", shipping: '{"since":"2026-11-27T15:00:00Z","hold":""}' }), "waiting_for_ci");
  assert.equal(jobState({ state: "pr_ready", shipping: '{"hold":"merge gate requires human review"}' }), "needs_review");
  assert.equal(jobState({ state: "pr_ready", shipping: "" }), "needs_review");
  assert.equal(jobState({ state: "pr_ready", shipping: "not-json" }), "needs_review");
  assert.equal(jobState({ state: "pr_ready", shipping: "null" }), "needs_review");
  assert.equal(jobState({ state: "pr_ready", shipping: "[]" }), "needs_review");
  assert.equal(jobState({ state: "done" }), "done");
  assert.equal(jobState({ state: "cancelled" }), "cancelled");
  assert.equal(jobState({ state: "failed" }), "failed");
  assert.equal(stateLabels.waiting, "Ожидает");
  assert.equal(stateLabels.waiting_for_ci, "Ожидает CI");
  assert.equal(stateLabels.needs_review, "Нужны вы");
  assert.equal(isWaitingForCI({ state: "pr_ready", shipping: '{"since":"2026-11-27T15:00:00Z","head":"abc"}' }), true);
  assert.equal(isWaitingForCI({ state: "pr_ready", shipping: '{"hold":"merge gate requires human review"}' }), false);
  assert.equal(isWaitingForCI({ state: "pr_ready" }), false);
  assert.equal(isWaitingForCI({ state: "pr_ready", shipping: "{invalid" }), false);
  assert.equal(isWaitingForCI({ state: "done", shipping: '{"since":"2026-11-27T15:00:00Z","head":"abc"}' }), false);
  assert.equal(isWaitingForCI(null), false);
  assert.equal(isFinished("waiting"), false);
  assert.equal(isFinished("waiting_for_ci"), false);
  assert.equal(isFinished("needs_review"), true);
  assert.equal(isFinished("queued"), false);
  assert.equal(isFinished("running"), false);
});

test("jobs list newest first", () => {
  const jobs = [{ id: "a", created_at: "2026-11-17T10:00:00Z" }, { id: "b", created_at: "2026-11-17T12:00:00Z" }];
  assert.deepEqual(newestFirst(jobs).map(job => job.id), ["b", "a"]);
});

test("a job a runner holds is running", () => {
  assert.deepEqual([...runningTickets([{ jobs: [{ ticket_id: "t_1" }] }, {}])], ["t_1"]);
});

test("helpers", () => {
  assert.equal(prLink({ repo: "owner/repo", pr_number: 4 }), "https://gitea.test/owner/repo/pulls/4");
  assert.equal(prLink({ repo: "owner/repo" }), "");
  assert.equal(formatDuration(5088), "5 с");
  assert.equal(formatDuration(125000), "2 мин 5 с");
  assert.equal(formatDuration(undefined), "");
});

test("the board puts each job in Queued, Running, Review or Done", () => {
  const at = minutes => new Date(Date.UTC(2026, 10, 19, 12, minutes)).toISOString();
  const tickets = [
    { id: "q_new", state: "working", created_at: at(5), updated_at: at(5) },
    { id: "q_old", state: "working", created_at: at(1), updated_at: at(1) },
    { id: "r", state: "working", created_at: at(2), updated_at: at(2) },
    { id: "ci", state: "pr_ready", shipping: '{"since":"2026-11-19T12:03:00Z","head":"abc"}', created_at: at(1), updated_at: at(3) },
    { id: "ok", state: "done", created_at: at(0), updated_at: at(3) },
    { id: "review", state: "pr_ready", created_at: at(0), updated_at: at(2) },
    { id: "gate", state: "waiting", created_at: at(0), updated_at: at(3) },
    { id: "held", state: "pr_ready", shipping: '{"hold":"merge gate requires human review"}', created_at: at(0), updated_at: at(4) },
    { id: "bad", state: "failed", created_at: at(0), updated_at: at(4) },
    { id: "stop", state: "cancelled", created_at: at(0), updated_at: at(1) },
    { id: "draft_old", state: "new", created_at: at(1), updated_at: at(1) },
    { id: "draft_new", state: "new", created_at: at(4), updated_at: at(4) },
  ];
  const board = boardOf(tickets, new Set(["r"]));
  assert.deepEqual(board.new.map(job => [job.ticket.id, job.state]), [["draft_new", "new"], ["draft_old", "new"]], "new jobs wait for a person, newest on top");
  assert.deepEqual(board.queued.map(job => job.ticket.id), ["q_old", "q_new"], "the next to run is on top");
  assert.deepEqual(board.running.map(job => [job.ticket.id, job.state]), [["bad", "failed"], ["ci", "waiting_for_ci"], ["r", "running"]], "a failed job stays in Running");
  assert.deepEqual(board.needs_review.map(job => [job.ticket.id, job.state]), [["held", "needs_review"], ["gate", "waiting"], ["review", "needs_review"]]);
  assert.deepEqual(board.done.map(job => [job.ticket.id, job.state]), [["ok", "done"], ["stop", "cancelled"]]);
});

test("each running job carries the step it is on and its last action", () => {
  const job = { ticket_id: "t_1", step: "work", action: "Run go test ./..." };
  const found = runningJobs([{ jobs: [job] }, { jobs: [{ ticket_id: "t_2" }] }, {}]);
  assert.equal(found.get("t_1"), job);
  assert.deepEqual([...found.keys()], ["t_1", "t_2"]);
});

test("a job's pull request says whether it is open, merged or closed", () => {
  assert.equal(prState({ pr_number: 4, pr_state: "open" }), "Открыт");
  assert.equal(prState({ pr_number: 4, pr_state: "merged" }), "Смержен");
  assert.equal(prState({ pr_number: 4, pr_state: "closed" }), "Закрыт");
  assert.equal(prState({ pr_number: 4 }), "");
  assert.equal(prState({ pr_state: "open" }), "");
  assert.equal(prSummary({ pr_number: 4, pr_state: "merged" }), "#4 · Смержен");
  assert.equal(prSummary({ pr_number: 4 }), "#4");
  assert.equal(prSummary({}), "");
});

test("a job that ended without a pull request has none, not none yet", () => {
  assert.equal(noPullRequest("queued"), "Пока нет");
  assert.equal(noPullRequest("running"), "Пока нет");
  assert.equal(noPullRequest("waiting"), "Пока нет");
  assert.equal(noPullRequest("needs_review"), "Нет");
  assert.equal(noPullRequest("done"), "Нет");
  assert.equal(noPullRequest("failed"), "Нет");
  assert.equal(noPullRequest("cancelled"), "Нет");
});

test("a failed job's reason is the last thing M-Factory said", () => {
  const entries = [
    { kind: "request", body: "Fix it" },
    { kind: "message", body: "https://gitea.test/owner/repo/pulls/4" },
    { kind: "comment", body: "Try again" },
    { kind: "message", body: "Preset \"gone\" is not in the factory." },
    { kind: "comment", body: "Hm" },
  ];
  assert.equal(failureReason(entries), "Preset \"gone\" is not in the factory.");
  assert.equal(failureReason([{ kind: "request", body: "Fix it" }]), "");
  assert.equal(failureReason(), "");
});

test("links in text are split out so they can be clicked", () => {
  assert.deepEqual(linkParts("Merged: https://gitea.test/owner/repo/pulls/642"), [{ text: "Merged: " }, { href: "https://gitea.test/owner/repo/pulls/642" }]);
  assert.deepEqual(linkParts("See https://example.com/a. Then http://example.com/b, and done"), [
    { text: "See " }, { href: "https://example.com/a" }, { text: ". Then " }, { href: "http://example.com/b" }, { text: ", and done" },
  ]);
  assert.deepEqual(linkParts("(https://example.com/x)"), [{ text: "(" }, { href: "https://example.com/x" }, { text: ")" }]);
  assert.deepEqual(linkParts("no links here, javascript:alert(1)"), [{ text: "no links here, javascript:alert(1)" }]);
  assert.deepEqual(linkParts(""), []);
});

test("a job's source has a label, and a link only when it is a web link", () => {
  assert.equal(sourceLabel("jira"), "Jira");
  assert.equal(sourceLabel("api"), "API");
  assert.equal(sourceLabel("web"), "Веб");
  assert.equal(sourceLabel("schedule"), "Расписание");
  assert.equal(sourceLabel("trigger"), "Триггер");
  assert.equal(sourceLabel("asana"), "Asana", "a tracker added later shows its name");
  assert.equal(sourceLabel(""), "Неизвестно");
  assert.equal(sourceLink({ source: "jira", source_url: "https://example.atlassian.net/x/issue/ENG-1" }), "https://example.atlassian.net/x/issue/ENG-1");
  assert.equal(sourceLink({ source: "api" }), "");
  assert.equal(sourceLink({ source: "jira", source_url: "javascript:alert(1)" }), "");
});

test("the source filter offers the sources the jobs came from, in a fixed order", () => {
  assert.deepEqual(sourcesOf([{ source: "jira" }, { source: "api" }, { source: "zendesk" }, { source: "web" }, { source: "jira" }, {}]), ["web", "api", "jira", "zendesk"]);
});

test("filtering by source shows only that source's jobs", () => {
  const tickets = [
    { id: "a", source: "jira", state: "working" },
    { id: "b", source: "api", state: "done" },
    { id: "c", source: "jira", state: "failed" },
  ];
  assert.deepEqual(filterJobs(tickets, { source: "jira" }).map(job => job.id), ["a", "c"]);
  assert.deepEqual(filterJobs(tickets, {}).map(job => job.id), ["a", "b", "c"]);
  assert.deepEqual(filterJobs(tickets, { source: "zendesk" }), []);
});

test("quick filters pick jobs by state, and count within the source", () => {
  const tickets = [
    { id: "run", source: "jira", state: "working" },
    { id: "queue", source: "jira", state: "working" },
    { id: "gate", source: "jira", state: "waiting" },
    { id: "review", source: "jira", state: "pr_ready", pr_number: 3, pr_state: "open" },
    { id: "merged", source: "api", state: "done" },
    { id: "bad", source: "api", state: "failed" },
    { id: "stop", source: "web", state: "cancelled" },
  ];
  const running = new Set(["run"]);
  const pick = quick => filterJobs(tickets, { quick }, running).map(job => job.id);
  assert.deepEqual(pick("running"), ["run"]);
  assert.deepEqual(pick("done"), ["review", "merged"]);
  assert.deepEqual(pick("failed"), ["bad"]);
  assert.deepEqual(pick("needs_person"), ["gate", "review"]);
  assert.deepEqual(pick("cancelled"), ["stop"]);
  assert.deepEqual(filterJobs(tickets, { source: "jira", quick: "done" }, running).map(job => job.id), ["review"]);
  assert.deepEqual(quickCounts(tickets, "", running), { new: 0, running: 1, done: 2, failed: 1, needs_person: 2, cancelled: 1 });
  assert.deepEqual(quickCounts(tickets, "jira", running), { new: 0, running: 1, done: 1, failed: 0, needs_person: 2, cancelled: 0 });
});

test("a job's pull request chip has its number, state and Gitea link", () => {
  assert.deepEqual(prChip({ repo: "owner/repo", pr_number: 4, pr_state: "merged" }), { number: 4, state: "merged", label: "Смержен", href: "https://gitea.test/owner/repo/pulls/4" });
  assert.deepEqual(prChip({ repo: "owner/repo", pr_number: 4 }), { number: 4, state: "", label: "", href: "https://gitea.test/owner/repo/pulls/4" });
  assert.equal(prChip({ repo: "owner/repo" }), null);
});

test("a job's original is named by the site it is on", () => {
  assert.equal(sourceLinkText("https://example.atlassian.net/team/issue/ENG-1/fix"), "Открыть в Jira");
  assert.equal(sourceLinkText("https://gitea.test/owner/repo/issues/7"), "Открыть в Gitea");
  assert.equal(sourceLinkText("https://acme.atlassian.net/browse/OPS-1"), "Открыть в Jira");
  assert.equal(sourceLinkText("https://tracker.example.com/1"), "Открыть в tracker.example.com");
  assert.equal(sourceLinkText("not a link"), "Открыть оригинал");
});

test("boardOf caps Done to the 20 most recent finished jobs while keeping Queued and Running uncapped", () => {
  const at = minutes => new Date(Date.UTC(2026, 10, 19, 12, minutes)).toISOString();
  const tickets = [];
  const running = new Set();
  for (let i = 0; i < 24; i++) {
    tickets.push({ id: `q_${i}`, state: "working", created_at: at(i), updated_at: at(i) });
  }
  for (let i = 0; i < 22; i++) {
    tickets.push({ id: `r_${i}`, state: "working", created_at: at(i), updated_at: at(i) });
    running.add(`r_${i}`);
  }
  for (let i = 0; i < 30; i++) {
    tickets.push({ id: `d_${i}`, state: i % 2 === 0 ? "done" : "cancelled", created_at: at(i), updated_at: at(i) });
  }
  const board = boardOf(tickets, running);
  assert.equal(boardDoneLimit, 20);
  assert.equal(board.queued.length, 24, "Queued stays uncapped");
  assert.equal(board.running.length, 22, "Running stays uncapped");
  assert.equal(board.done.length, 20, "Done is capped to 20 cards");
  assert.equal(board.doneTotal, 30, "doneTotal keeps the full finished count");
  assert.equal(board.done[0].ticket.id, "d_29", "most recently updated finished job is first");
  assert.equal(board.done[19].ticket.id, "d_10", "20th most recently updated finished job is last");
});

test("ticketsPath builds board and paginated list queries with filters", () => {
  assert.equal(ticketsPath({ view: "board" }), "/api/v1/tickets?view=board&done_limit=20");
  assert.equal(ticketsPath({ view: "board", source: "jira", quick: "failed" }), "/api/v1/tickets?source=jira&state=failed&view=board&done_limit=20");
  assert.equal(ticketsPath({ view: "list", page: 0 }), `/api/v1/tickets?limit=${listPageSize}&offset=0`);
  assert.equal(ticketsPath({ view: "list", page: 4, pageSize: 50 }), "/api/v1/tickets?limit=50&offset=200");
  assert.equal(ticketsPath({ view: "list", page: 1, pageSize: 25, source: "api", quick: "done" }), "/api/v1/tickets?source=api&state=done%2Cpr_ready&limit=25&offset=25");
  assert.equal(ticketsPath({ view: "list", page: 0, quick: "needs_person" }), `/api/v1/tickets?state=pr_ready%2Cwaiting&limit=${listPageSize}&offset=0`);
  assert.equal(ticketsPath({ view: "list", page: 0, quick: "running" }), `/api/v1/tickets?state=running&limit=${listPageSize}&offset=0`);
});

test("paginationOf computes page bounds and navigation flags beyond 200 jobs", () => {
  assert.deepEqual(paginationOf({ total: 230, offset: 0, count: 50, pageSize: 50 }), { page: 1, totalPages: 5, start: 1, end: 50, total: 230, hasPrev: false, hasNext: true });
  assert.deepEqual(paginationOf({ total: 230, offset: 200, count: 30, pageSize: 50 }), { page: 5, totalPages: 5, start: 201, end: 230, total: 230, hasPrev: true, hasNext: false });
  assert.deepEqual(paginationOf({ total: 0, offset: 0, count: 0, pageSize: 50 }), { page: 1, totalPages: 1, start: 0, end: 0, total: 0, hasPrev: false, hasNext: false });
  assert.deepEqual(orderSources(["jira", "web", "", "api", "jira"]), ["web", "api", "jira"]);
});

test("merge gate helpers normalize risk levels, decisions, and absent verdicts", () => {
  assert.deepEqual(mergeGateRisk({ merge_gate_risk: "low" }), { level: "low", label: "Низкий" });
  assert.deepEqual(mergeGateRisk({ merge_gate_risk: "medium" }), { level: "medium", label: "Средний" });
  assert.deepEqual(mergeGateRisk({ merge_gate_risk: " HIGH " }), { level: "high", label: "Высокий" });
  assert.equal(mergeGateRisk({ merge_gate_risk: "unknown" }), null);
  assert.equal(mergeGateRisk({}), null);

  assert.deepEqual(mergeGateDecision({ merge_gate_decision: "approve" }), { value: "approve", label: "Утверждён" });
  assert.deepEqual(mergeGateDecision({ merge_gate_decision: "human_review" }), { value: "human_review", label: "Ревью человеком" });
  assert.equal(mergeGateDecision({ merge_gate_decision: "other" }), null);
  assert.equal(mergeGateDecision({}), null);

  assert.deepEqual(mergeGate({
    merge_gate_decision: "human_review",
    merge_gate_risk: "high",
    merge_gate_reason: "  Touches auth middleware. ",
  }), {
    decision: { value: "human_review", label: "Ревью человеком" },
    risk: { level: "high", label: "Высокий" },
    reason: "Touches auth middleware.",
  });
  assert.deepEqual(mergeGate({ merge_gate_risk: "medium" }), {
    decision: null,
    risk: { level: "medium", label: "Средний" },
    reason: "",
  });
  assert.deepEqual(mergeGate({ merge_gate_reason: "Held by policy." }), {
    decision: null,
    risk: null,
    reason: "Held by policy.",
  });
  assert.equal(mergeGate({}), null);
  assert.equal(mergeGate({ merge_gate_decision: "", merge_gate_risk: "  ", merge_gate_reason: "  " }), null);
});

test("gateQuestions keeps questions with an id and text, and gateAnswers needs every answer", () => {
  assert.deepEqual(gateQuestions(null), []);
  assert.deepEqual(gateQuestions({ questions: "Q-1" }), []);
  const questions = gateQuestions({ questions: [
    { id: " Q-1 ", question: " Which login? ", options: ["SSO", " ", 3, " Password "] },
    { id: "Q-2", question: "Lock accounts?" },
    { id: "", question: "No id" },
    { id: "Q-4", question: "  " },
  ] });
  assert.deepEqual(questions, [
    { id: "Q-1", question: "Which login?", options: ["SSO", "Password"] },
    { id: "Q-2", question: "Lock accounts?", options: [] },
  ]);
  assert.equal(gateAnswers([], {}), null);
  assert.equal(gateAnswers(questions, { "Q-1": "SSO" }), null);
  assert.equal(gateAnswers(questions, { "Q-1": "SSO", "Q-2": " \n " }), null);
  assert.deepEqual(gateAnswers(questions, { "Q-1": " SSO ", "Q-2": "Yes", "Q-9": "ignored" }), { answers: [{ id: "Q-1", answer: "SSO" }, { id: "Q-2", answer: "Yes" }] });
});

test("jobs filter by tag, on the server and in a given list", () => {
  assert.equal(ticketsPath({ view: "board", tag: "срочно" }), "/api/v1/tickets?tag=%D1%81%D1%80%D0%BE%D1%87%D0%BD%D0%BE&view=board&done_limit=20");
  const tickets = [
    { id: "a", state: "done", tags: [{ name: "backend", color: "#a689f5" }] },
    { id: "b", state: "done", tags: [] },
    { id: "c", state: "done" },
  ];
  assert.deepEqual(filterJobs(tickets, { tag: "backend" }).map(job => job.id), ["a"]);
  assert.deepEqual(filterJobs(tickets, {}).map(job => job.id), ["a", "b", "c"]);
});

test("archivePath asks for one page of finished jobs that left the board, the latest first", () => {
  assert.equal(archivePath(), `/api/v1/tickets?archive=only&sort=updated&limit=${listPageSize}&offset=0`);
  assert.equal(archivePath({ page: 2, pageSize: 25 }), "/api/v1/tickets?archive=only&sort=updated&limit=25&offset=50");
  assert.equal(archivePath({ page: -3 }), `/api/v1/tickets?archive=only&sort=updated&limit=${listPageSize}&offset=0`);
  assert.equal(archivePath({ search: "  Кнопка 100% " }), `/api/v1/tickets?archive=only&sort=updated&limit=${listPageSize}&offset=0&q=%D0%9A%D0%BD%D0%BE%D0%BF%D0%BA%D0%B0+100%25`);
  assert.equal(archivePath({ search: "   " }), `/api/v1/tickets?archive=only&sort=updated&limit=${listPageSize}&offset=0`, "a blank search is no search");
});

test("archiveNote tells when a finished job leaves the board, in the right Russian plural", () => {
  assert.match(archiveNote(7), /через 7 дней/);
  assert.match(archiveNote(1), /через 1 день/);
  assert.match(archiveNote(2), /через 2 дня/);
  assert.match(archiveNote(11), /через 11 дней/);
  assert.match(archiveNote(21), /через 21 день/);
  assert.doesNotMatch(archiveNote(undefined), /через/);
});
