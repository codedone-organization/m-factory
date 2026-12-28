// The AI page's chat. The server keeps no conversation: every message sends the
// whole conversation, and the answer comes back as one JSON event per line.

import { SignedOutError } from "./api.js";
import { t } from "./i18n.js";

// newAssistantMessage is an answer that has not started yet.
export function newAssistantMessage() {
  return { role: "assistant", content: "", actions: [], error: "" };
}

// applyEvent adds one server event to the answer being written. Lines of text
// join with newlines, so an answer keeps its paragraphs; actions are what the
// agent did while it worked. Progress notes of the server (status) are not shown.
export function applyEvent(message, event) {
  switch (event.type) {
    case "text":
      return { ...message, content: message.content ? `${message.content}\n${event.text}` : event.text };
    case "action":
      return { ...message, actions: [...message.actions, event.text] };
    case "error":
      return { ...message, error: message.error ? `${message.error}\n${event.text}` : event.text };
    default:
      return message;
  }
}

// conversationFor is what the server gets: the finished messages that say
// something. An answer that failed or was stopped before it said anything is
// left out, so the agent is not asked to continue from nothing.
export function conversationFor(messages) {
  return messages
    .filter(message => message.content.trim())
    .map(({ role, content }) => ({ role, content: content.trim() }));
}

// canSend says whether the composer can send: there is a message and no
// answer is being written.
export function canSend(text, working) {
  return !working && text.trim().length > 0;
}

// readEvents calls onEvent for each JSON line of a streamed response. A line
// the browser has only half of waits for the rest.
export async function readEvents(response, onEvent) {
  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  let pending = "";
  const flush = line => {
    if (!line.trim()) return;
    let event;
    try {
      event = JSON.parse(line);
    } catch {
      return;
    }
    onEvent(event);
  };
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    pending += decoder.decode(value, { stream: true });
    const lines = pending.split("\n");
    pending = lines.pop();
    lines.forEach(flush);
  }
  pending += decoder.decode();
  flush(pending);
}

// sendMessage asks the agent to answer the conversation. It resolves when the
// answer has finished; onEvent sees everything that arrives before that.
export async function sendMessage(messages, onEvent, signal) {
  const response = await fetch("/api/v1/ai/chat", {
    method: "POST",
    signal,
    headers: { Accept: "application/x-ndjson", "Content-Type": "application/json" },
    body: JSON.stringify({ messages }),
  });
  if (response.status === 401) throw new SignedOutError();
  if (!response.ok) {
    const failure = await response.json().catch(() => ({}));
    throw new Error(failure.error || t("Запрос не выполнен ({status})", { status: response.status }));
  }
  await readEvents(response, onEvent);
}

// reloadSummary says what applying the configuration did.
export function reloadSummary(result) {
  const changed = result?.changed || [];
  const restart = result?.restart_needed || [];
  const parts = [];
  parts.push(changed.length ? t("Применено: {changes}.", { changes: changed.join("; ") }) : t("Конфигурация перечитана, изменений нет."));
  if (restart.length) parts.push(t("Нужен перезапуск control plane: {settings}.", { settings: restart.join(", ") }));
  return parts.join(" ");
}
