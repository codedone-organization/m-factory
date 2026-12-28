import assert from "node:assert/strict";
import test from "node:test";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { createServer } from "vite";

async function load(context) {
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom" });
  context.after(() => server.close());
  return server.ssrLoadModule("/src/runners.jsx");
}

const ago = seconds => new Date(Date.now() - seconds * 1000).toISOString();

test("Runners shows each runner and when it last made contact", async context => {
  const { RunnersPage, runnerConfigSnippet, runnerOnline, runnerStartCommand } = await load(context);
  const now = Date.parse("2026-10-15T20:00:00Z");
  assert.equal(runnerOnline({ last_contact: "2026-10-15T19:59:00Z" }, now), true);
  assert.equal(runnerOnline({ last_contact: "2026-10-15T19:58:00Z" }, now), false);
  assert.match(runnerConfigSnippet("https://m-factory.example"), /^control_plane: https:\/\/m-factory\.example\ntoken_file: \.m-factory\/runner\.token/);
  assert.match(runnerConfigSnippet(""), /^control_plane: http:\/\/localhost:7331\n/);
  assert.equal(runnerStartCommand, "m-runner start");
  const html = renderToStaticMarkup(React.createElement(RunnersPage, { loaded: true, runners: [{ name: "mac-mini", last_contact: new Date().toISOString() }, { name: "lost", last_contact: "2026-01-01T00:00:00Z" }] }));
  for (const want of [/mac-mini/, /В сети/, /Не отвечает/, /На связи/, /1 из 2 в сети, занято 0 из 1 слота/]) assert.match(html, want);
  const emptyAdmin = renderToStaticMarkup(React.createElement(RunnersPage, { loaded: true, runners: [], role: "admin" }));
  assert.match(emptyAdmin, /href="#\/settings\/tokens"/);
  assert.match(emptyAdmin, /m-runner start/);
  const emptyMember = renderToStaticMarkup(React.createElement(RunnersPage, { loaded: true, runners: [], role: "member" }));
  assert.doesNotMatch(emptyMember, /#\/settings\/tokens/);
  assert.match(emptyMember, /попросите администратора/);
  assert.match(emptyMember, /m-runner start/);
});

test("Runners shows where each runner runs, its slots and what it is doing", async context => {
  const { RunnersPage, runnerKindLabel } = await load(context);
  assert.equal(runnerKindLabel("local"), "Локальный");
  assert.equal(runnerKindLabel("kubernetes"), "Kubernetes");
  assert.equal(runnerKindLabel("docker"), "Docker");
  assert.equal(runnerKindLabel("docker (runsc)"), "Docker (runsc)");
  const runners = [
    { name: "cluster", kind: "kubernetes", slots: 4, last_contact: ago(5), jobs: [
      { run_id: "r1", ticket_id: "t_1", title: "Add dark mode", kind: "agent", started_at: ago(120) },
      { run_id: "r2", ticket_id: "t_2", title: "Fix login", kind: "agent", started_at: ago(30) },
    ] },
    { name: "mac-mini", kind: "local", slots: 1, last_contact: ago(5), jobs: [] },
    { name: "docker-box", kind: "docker", slots: 2, last_contact: ago(5), jobs: [] },
    { name: "gvisor-box", kind: "docker (runsc)", slots: 2, last_contact: ago(5), jobs: [] },
  ];
  const html = renderToStaticMarkup(React.createElement(RunnersPage, { loaded: true, runners, queue: { waiting: 3, oldest_queued_at: ago(250) } }));
  for (const want of [/Kubernetes/, /Локальный/, /Docker<\/span>/, /Docker \(runsc\)/, /Занято 2 из 4 слотов/, /Занято 0 из 1 слота/, /4 из 4 в сети, занято 2 из 9 слотов/, /href="#\/jobs\/t_1"/, /Add dark mode/, /Fix login/, /3 прогона ждут раннер, самый давний — 4 мин 1\d с/]) assert.match(html, want);
  assert.doesNotMatch(html, /не могут начаться/);
});

test("the queue line says how many runs wait and for how long", async context => {
  const { queueLine, stalled } = await load(context);
  const now = Date.parse("2026-11-10T09:01:00Z");
  assert.equal(queueLine(undefined, now), "");
  assert.equal(queueLine({ waiting: 0 }, now), "");
  assert.equal(queueLine({ waiting: 1, oldest_queued_at: "2026-11-10T09:00:20Z" }, now), "1 прогон ждёт раннер уже 40 с");
  assert.equal(queueLine({ waiting: 2, oldest_queued_at: "2026-11-10T09:02:00Z" }, now), "2 прогона ждут раннер, самый давний — 0 с");
  assert.equal(queueLine({ waiting: 1 }, now), "1 прогон ждёт раннер");
  assert.equal(stalled([{ last_contact: "2026-11-10T08:00:00Z" }], { waiting: 1 }, now), true);
  assert.equal(stalled([{ last_contact: "2026-11-10T09:00:30Z" }], { waiting: 1 }, now), false);
  assert.equal(stalled([], { waiting: 0 }, now), false);
});

test("the slot meter lights one segment per busy slot", async context => {
  const { SlotMeter } = await load(context);
  const meter = renderToStaticMarkup(React.createElement(SlotMeter, { busy: 2, slots: 4 }));
  assert.match(meter, /aria-label="Занято 2 из 4 слотов"/);
  assert.equal(meter.match(/<span data-busy="true">/g).length, 2);
  assert.equal(meter.match(/<span/g).length, 5);
  const large = renderToStaticMarkup(React.createElement(SlotMeter, { busy: 8, slots: 32 }));
  assert.match(large, /slot-meter-bar/, "a large runner gets one bar, not 32 segments");
  assert.match(large, /width:25%/);
});

test("Runners shows the agent harnesses each runner has", async context => {
  const { RunnersPage, runnerHarnesses } = await load(context);
  assert.deepEqual(runnerHarnesses({ harnesses: ["steps", "agy", "claude"] }), ["agy", "claude"]);
  assert.deepEqual(runnerHarnesses({ harnesses: ["steps"] }), []);
  const html = renderToStaticMarkup(React.createElement(RunnersPage, { loaded: true, runners: [{ name: "vm", harnesses: ["steps", "agy", "claude"], last_contact: new Date().toISOString() }, { name: "old", harnesses: ["steps"], last_contact: new Date().toISOString() }] }));
  assert.match(html, /<span>Antigravity<\/span>.*<span>Claude Code<\/span>/);
  assert.equal((html.match(/runner-harnesses/g) || []).length, 1);
});

test("Runners says which harness queued runs wait for, and offers to remove idle offline runners", async context => {
  const { RunnersPage, harnessWaits, removable } = await load(context);
  assert.deepEqual(harnessWaits(undefined), []);
  assert.deepEqual(harnessWaits({ waiting: 3, blocked: [{ harnesses: ["codex"], waiting: 2 }, { harnesses: ["agy", "claude"], waiting: 1 }] }), [
    "2 прогона ждут раннер с Codex",
    "1 прогон ждёт раннер с Antigravity и Claude Code",
  ]);
  const now = Date.parse("2026-11-10T09:01:00Z");
  assert.equal(removable({ last_contact: "2026-11-01T09:00:00Z", jobs: [] }, now), true);
  assert.equal(removable({ last_contact: "2026-11-01T09:00:00Z", jobs: [{ run_id: "r1" }] }, now), false, "a runner holding a job stays");
  assert.equal(removable({ last_contact: "2026-11-10T09:00:30Z", jobs: [] }, now), false, "an online runner stays");

  const runners = [
    { name: "laptop", harnesses: ["steps", "claude"], probed: true, last_contact: ago(5), jobs: [] },
    { name: "old-laptop", last_contact: "2026-01-01T00:00:00Z", jobs: [] },
  ];
  const html = renderToStaticMarkup(React.createElement(RunnersPage, { loaded: true, runners, queue: { waiting: 1, blocked: [{ harnesses: ["codex"], waiting: 1 }] } }));
  assert.match(html, /1 прогон ждёт раннер с Codex\. Ни у одного раннера в сети его нет\./);
  assert.match(html, /Установите harness на раннер/);
  assert.equal((html.match(/aria-label="Удалить /g) || []).length, 1);
  assert.match(html, /aria-label="Удалить old-laptop"/);
  const two = renderToStaticMarkup(React.createElement(RunnersPage, { loaded: true, runners, queue: { waiting: 1, blocked: [{ harnesses: ["agy", "codex"], waiting: 1 }] } }));
  assert.match(two, /1 прогон ждёт раннер с Antigravity и Codex\. Ни у одного раннера в сети их нет\./);
  const shared = renderToStaticMarkup(React.createElement(RunnersPage, { loaded: true, runners, queue: { waiting: 3, blocked: [{ harnesses: ["codex"], waiting: 2 }, { harnesses: ["codex"], waiting: 1 }] } }));
  assert.match(shared, /Ни у одного раннера в сети его нет\./);
  const clear = renderToStaticMarkup(React.createElement(RunnersPage, { loaded: true, runners, queue: { waiting: 1 } }));
  assert.doesNotMatch(clear, /ждёт раннер с|ждут раннер с/);
});

test("Runners shows each runner's label pills and missing label warnings", async context => {
  const { RunnersPage, runnerLabels, harnessWaits } = await load(context);
  assert.deepEqual(runnerLabels({ labels: ["arm64", "macos"] }), ["arm64", "macos"]);
  assert.deepEqual(runnerLabels({}), []);
  assert.deepEqual(harnessWaits({ waiting: 2, blocked: [{ labels: ["gpu"], waiting: 1 }, { harnesses: ["codex"], labels: ["arm64", "macos"], waiting: 1 }] }), [
    "1 прогон ждёт раннер с меткой gpu",
    "1 прогон ждёт раннер с Codex и метками arm64 и macos",
  ]);
  const runners = [
    { name: "mac-mini", kind: "local", harnesses: ["steps", "claude"], labels: ["arm64", "macos"], probed: true, last_contact: ago(5), jobs: [] },
    { name: "plain-vm", kind: "local", harnesses: ["steps", "claude"], labels: [], probed: true, last_contact: ago(5), jobs: [] },
  ];
  const html = renderToStaticMarkup(React.createElement(RunnersPage, {
    loaded: true,
    runners,
    queue: { waiting: 1, blocked: [{ labels: ["gpu"], waiting: 1 }] },
  }));
  assert.equal((html.match(/class="runner-labels"/g) || []).length, 1);
  assert.match(html, /<span class="runner-label">arm64<\/span><span class="runner-label">macos<\/span>/);
  assert.match(html, /1 прогон ждёт раннер с меткой gpu\. Ни у одного раннера в сети её нет\./);
  assert.match(html, /Добавьте метку раннеру в runner\.yaml/);
});
