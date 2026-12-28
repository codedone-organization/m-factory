import assert from "node:assert/strict";
import test from "node:test";
import { applyEvent, canSend, conversationFor, newAssistantMessage, readEvents, reloadSummary } from "./ai.js";

test("an answer grows from the events the server streams", () => {
  let message = newAssistantMessage();
  for (const event of [
    { type: "status", text: "Updating 2 repository copies…" },
    { type: "action", text: "Read config.yaml" },
    { type: "text", text: "The default pipeline is coding." },
    { type: "text", text: "" },
    { type: "text", text: "It has three steps." },
    { type: "done" },
  ]) message = applyEvent(message, event);
  assert.equal(message.content, "The default pipeline is coding.\n\nIt has three steps.");
  assert.deepEqual(message.actions, ["Read config.yaml"]);
  assert.equal("notes" in message, false, "the server's progress notes are not shown");
  assert.equal(message.error, "");
});

test("errors collect on the answer that failed", () => {
  let message = applyEvent(newAssistantMessage(), { type: "error", text: "codex is not installed" });
  message = applyEvent(message, { type: "error", text: "and more" });
  assert.equal(message.error, "codex is not installed\nand more");
});

test("the server gets only what was said, and not an answer that failed empty", () => {
  const failed = { ...newAssistantMessage(), error: "boom" };
  const answered = { ...newAssistantMessage(), content: " The default is coding. ", actions: ["Read config.yaml"] };
  assert.deepEqual(conversationFor([{ role: "user", content: " first " }, failed, { role: "user", content: "again" }, answered]), [
    { role: "user", content: "first" },
    { role: "user", content: "again" },
    { role: "assistant", content: "The default is coding." },
  ]);
});

test("a message sends when it says something and no answer is being written", () => {
  assert.equal(canSend("hi", false), true);
  assert.equal(canSend("  \n", false), false);
  assert.equal(canSend("hi", true), false);
});

function streamOf(...chunks) {
  const encoder = new TextEncoder();
  return { body: new ReadableStream({ start(controller) { chunks.forEach(chunk => controller.enqueue(encoder.encode(chunk))); controller.close(); } }) };
}

test("events are read line by line, even when a chunk ends in the middle of one", async () => {
  const events = [];
  await readEvents(streamOf('{"type":"text","te', 'xt":"Привет"}\n{"type":"action","text":"Read x"}\nnot json\n', '{"type":"done"}'), event => events.push(event));
  assert.deepEqual(events, [{ type: "text", text: "Привет" }, { type: "action", text: "Read x" }, { type: "done" }]);
});

test("applying the configuration says what changed and what needs a restart", () => {
  assert.equal(reloadSummary({ changed: [] }), "Конфигурация перечитана, изменений нет.");
  assert.equal(reloadSummary({ changed: ["server.default_pipeline: a -> b"], restart_needed: ["server.listen"] }), "Применено: server.default_pipeline: a -> b. Нужен перезапуск control plane: server.listen.");
});
