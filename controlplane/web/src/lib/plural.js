import { pluralWord } from "../i18n.js";

// plural picks the word form for a count in the interface's language. Callers
// pass the Russian forms one (1, 21, 101), few (2–4, 22–24) and many (0, 5–20,
// 25–30, 11–14); English takes its two forms from the dictionary.
export function plural(count, one, few, many) {
  return pluralWord(count, one, few, many);
}

// countOf is a count followed by its word in the right form, such as
// "1 задача", "3 задачи" or "5 задач" (or "1 job", "3 jobs").
export function countOf(count, one, few, many) {
  return `${count} ${plural(count, one, few, many)}`;
}
