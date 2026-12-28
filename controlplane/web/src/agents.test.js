import test from "node:test";
import assert from "node:assert/strict";
import { agentSummary, agentTitle, harnessLabel, harnessList, labelList, pipelineAgents, waitingForRunner } from "./agents.js";

test("an agent is summed up by its model, or its harness's default", () => {
  assert.equal(agentSummary({ name: "review", harness: "agy", model: "gemini-4-neon-high" }), "gemini-4-neon-high");
  assert.equal(agentSummary({ name: "implement", harness: "claude" }), "Claude Code по умолчанию");
  assert.equal(harnessLabel("mystery"), "mystery");
  assert.equal(agentTitle({ name: "review", harness: "codex" }), "Агент review, harness Codex, модель по умолчанию для harness");
});

test("a pipeline's agents are listed once each, in the order steps run them", () => {
  const review = { name: "review", harness: "agy", model: "gemini-4-neon-high" };
  const revise = { name: "revise", harness: "claude" };
  const pipeline = { steps: [{ name: "checkout", agents: [] }, { name: "review", agents: [review] }, { name: "revise", agents: [revise, review] }] };
  assert.deepEqual(pipelineAgents(pipeline), [review, revise]);
  assert.deepEqual(pipelineAgents(undefined), []);
});

test("a queued job says which harnesses and labels it waits for", () => {
  assert.equal(harnessList([]), "");
  assert.equal(harnessList(["codex"]), "Codex");
  assert.equal(harnessList(["agy", "claude", "codex"]), "Antigravity, Claude Code и Codex");
  assert.equal(labelList([]), "");
  assert.equal(labelList(["macos"]), "меткой macos");
  assert.equal(labelList(["arm64", "gpu", "macos"]), "метками arm64, gpu и macos");
  assert.equal(waitingForRunner(), "Ожидает раннер");
  assert.equal(waitingForRunner(["codex"]), "Ожидает раннер с Codex");
  assert.equal(waitingForRunner([], ["macos"]), "Ожидает раннер с меткой macos");
  assert.equal(waitingForRunner(["codex"], ["arm64", "macos"]), "Ожидает раннер с Codex и метками arm64 и macos");
});
