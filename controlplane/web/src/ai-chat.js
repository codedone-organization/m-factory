// The AI chat lives here, not in the page, so it survives going to another page
// of the app and back: the conversation, the draft and an answer that is still
// being written. Signing out clears it.

import { SignedOutError } from "./api.js";
import { applyEvent, canSend, conversationFor, newAssistantMessage, sendMessage } from "./ai.js";

const empty = { messages: [], draft: "", working: false };

// createChat makes a chat store. send is how a conversation is sent, and is
// replaced in tests.
export function createChat(send = sendMessage) {
  let state = empty;
  let controller = null;
  const listeners = new Set();

  const set = change => {
    state = { ...state, ...change };
    listeners.forEach(listener => listener());
  };
  // The answer being written is always the last message.
  const updateLast = change => set({ messages: state.messages.map((message, index) => index === state.messages.length - 1 ? change(message) : message) });

  return {
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    getState: () => state,
    setDraft: draft => set({ draft }),
    // ask sends text as the next message and resolves when the answer is done.
    // onSignedOut is called when the server says the session ended.
    async ask(text, onSignedOut) {
      if (!canSend(text, state.working)) return;
      const history = [...state.messages, { role: "user", content: text.trim() }];
      const mine = new AbortController();
      controller = mine;
      set({ messages: [...history, newAssistantMessage()], draft: "", working: true });
      try {
        await send(conversationFor(history), event => { if (controller === mine) updateLast(message => applyEvent(message, event)); }, mine.signal);
      } catch (failure) {
        if (controller !== mine) return; // this chat was cleared meanwhile
        if (failure instanceof SignedOutError) onSignedOut?.();
        else if (failure.name !== "AbortError") updateLast(message => applyEvent(message, { type: "error", text: failure.message }));
      } finally {
        if (controller === mine) {
          controller = null;
          set({ working: false });
        }
      }
    },
    // stop ends the answer being written and keeps what it said so far.
    stop() { controller?.abort(); },
    // clear forgets the whole chat, and stops an answer being written.
    clear() {
      const running = controller;
      controller = null;
      state = empty;
      running?.abort();
      listeners.forEach(listener => listener());
    },
  };
}

export const chat = createChat();
