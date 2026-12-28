import assert from "node:assert/strict";
import test from "node:test";
import { SignedOutError } from "./api.js";
import { createChat } from "./ai-chat.js";

// A send that waits for the test to say what the server streams.
function pending() {
  const call = {};
  call.send = (messages, onEvent, signal) => new Promise((resolve, reject) => {
    Object.assign(call, { messages, emit: onEvent, finish: resolve, fail: reject, signal });
    signal.addEventListener("abort", () => reject(Object.assign(new Error("aborted"), { name: "AbortError" })));
  });
  return call;
}

test("an answer arrives in the chat while nobody is looking at it", async () => {
  const call = pending();
  const chat = createChat(call.send);
  let notified = 0;
  chat.subscribe(() => notified++);
  const asking = chat.ask("  hello  ");
  assert.deepEqual(chat.getState().messages.map(message => [message.role, message.content]), [["user", "hello"], ["assistant", ""]]);
  assert.equal(chat.getState().working, true);
  call.emit({ type: "text", text: "Hi!" });
  call.finish();
  await asking;
  assert.equal(chat.getState().messages[1].content, "Hi!");
  assert.equal(chat.getState().working, false);
  assert.ok(notified >= 3, "subscribers hear every change");
  assert.deepEqual(call.messages, [{ role: "user", content: "hello" }]);
});

test("the draft stays, and sending clears it", async () => {
  const call = pending();
  const chat = createChat(call.send);
  chat.setDraft("half a thought");
  assert.equal(chat.getState().draft, "half a thought");
  const asking = chat.ask("half a thought");
  assert.equal(chat.getState().draft, "");
  call.finish();
  await asking;
});

test("a second message waits until the answer is done", async () => {
  const call = pending();
  const chat = createChat(call.send);
  const first = chat.ask("one");
  await chat.ask("two");
  assert.equal(chat.getState().messages.length, 2, "nothing was added while an answer was being written");
  call.finish();
  await first;
});

test("stopping keeps what the answer said so far", async () => {
  const call = pending();
  const chat = createChat(call.send);
  const asking = chat.ask("question");
  call.emit({ type: "text", text: "Partly" });
  chat.stop();
  await asking;
  assert.equal(chat.getState().messages[1].content, "Partly");
  assert.equal(chat.getState().messages[1].error, "");
  assert.equal(chat.getState().working, false);
});

test("a failed request shows on the answer, and a signed-out one tells the app", async () => {
  const call = pending();
  const chat = createChat(call.send);
  const asking = chat.ask("question");
  call.fail(new Error("the AI is answering other chats"));
  await asking;
  assert.equal(chat.getState().messages[1].error, "the AI is answering other chats");

  const second = pending();
  const other = createChat(second.send);
  let signedOut = 0;
  const waiting = other.ask("question", () => signedOut++);
  second.fail(new SignedOutError());
  await waiting;
  assert.equal(signedOut, 1);
});

test("clearing forgets the chat and ignores what an old answer still sends", async () => {
  const call = pending();
  const chat = createChat(call.send);
  const asking = chat.ask("secret question");
  chat.clear();
  assert.deepEqual(chat.getState(), { messages: [], draft: "", working: false });
  call.emit({ type: "text", text: "late words" });
  await asking;
  assert.deepEqual(chat.getState().messages, []);
  assert.equal(call.signal.aborted, true, "the answer being written was stopped");
});
