import React, { useEffect, useId, useState } from "react";
import { LoaderCircle, Plus, X } from "lucide-react";
import { api, SignedOutError } from "./api.js";
import { t } from "./i18n.js";

// A tag's colour comes from the server as #rrggbb; anything else falls back to
// the muted text colour.
export function tagStyle(tag) {
  const color = /^#[0-9a-f]{6}$/i.test(tag?.color || "") ? tag.color : "var(--muted-foreground)";
  return { "--tag": color };
}

// TagChip is one tag in its colour, with a remove button when onRemove is set.
export function TagChip({ tag, onRemove, disabled = false }) {
  return <span className="tag-chip" style={tagStyle(tag)}>
    <span className="tag-chip-dot" aria-hidden="true" />
    <span className="tag-chip-name">{tag.name}</span>
    {onRemove && <button type="button" className="tag-chip-remove" onClick={() => onRemove(tag)} disabled={disabled} aria-label={t("Убрать метку {name}", { name: tag.name })} title={t("Убрать метку")}>
      <X className="size-3" aria-hidden="true" />
    </button>}
  </span>;
}

// TagList shows a job's tags, or nothing when it has none.
export function TagList({ tags }) {
  if (!Array.isArray(tags) || tags.length === 0) return null;
  return <span className="tag-list">{tags.map(tag => <TagChip key={tag.name} tag={tag} />)}</span>;
}

// TagEditor puts tags on a job. A name no tag has yet creates the tag, with
// its own colour; known tags are offered as you type.
export function TagEditor({ ticketID, tags = [], onDone, onSignedOut }) {
  const [known, setKnown] = useState([]);
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const listID = useId();
  useEffect(() => {
    let stopped = false;
    api("/api/v1/tags").then(data => { if (!stopped) setKnown(Array.isArray(data?.tags) ? data.tags : []); }).catch(() => {});
    return () => { stopped = true; };
  }, [tags.length]);

  async function save(names) {
    setBusy(true);
    setError("");
    try {
      await api(`/api/v1/tickets/${encodeURIComponent(ticketID)}/tags`, { method: "PUT", body: { tags: names } });
      setName("");
      await onDone?.();
    } catch (failure) {
      if (failure instanceof SignedOutError) {
        onSignedOut?.();
        return;
      }
      setError(failure.message);
    } finally {
      setBusy(false);
    }
  }

  function add(event) {
    event.preventDefault();
    const next = name.trim();
    if (!next) return;
    if (tags.some(tag => tag.name.toLowerCase() === next.toLowerCase())) {
      setName("");
      return;
    }
    save([...tags.map(tag => tag.name), next]);
  }

  const offered = known.filter(tag => !tags.some(own => own.name.toLowerCase() === tag.name.toLowerCase()));
  return <div className="tag-editor">
    <span className="tag-list">
      {tags.map(tag => <TagChip key={tag.name} tag={tag} disabled={busy} onRemove={removed => save(tags.filter(item => item.name !== removed.name).map(item => item.name))} />)}
      <form className="tag-add" onSubmit={add}>
        <input
          className="field-control tag-add-input"
          list={listID}
          value={name}
          onChange={event => setName(event.target.value)}
          placeholder={t("Добавить метку")}
          aria-label={t("Новая метка")}
          maxLength={40}
          disabled={busy}
        />
        <datalist id={listID}>{offered.map(tag => <option key={tag.name} value={tag.name} />)}</datalist>
        <button type="submit" className="tag-add-button" disabled={busy || !name.trim()} aria-label={t("Добавить метку")} title={t("Добавить метку")}>
          {busy ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <Plus className="size-3.5" aria-hidden="true" />}
        </button>
      </form>
    </span>
    {error && <p className="form-error" role="alert">{error}</p>}
  </div>;
}

// TagPicker chooses tags for a job not created yet: known tags in their
// colours, new names in the plain colour until the job creates them.
export function TagPicker({ id, value = [], onChange, disabled = false }) {
  const [known, setKnown] = useState([]);
  const [name, setName] = useState("");
  const listID = useId();
  useEffect(() => {
    let stopped = false;
    api("/api/v1/tags").then(data => { if (!stopped) setKnown(Array.isArray(data?.tags) ? data.tags : []); }).catch(() => {});
    return () => { stopped = true; };
  }, []);
  const tagFor = picked => known.find(tag => tag.name.toLowerCase() === picked.toLowerCase()) || { name: picked, color: "" };

  function add() {
    const next = name.trim().split(/\s+/).join(" ");
    setName("");
    if (!next || value.some(picked => picked.toLowerCase() === next.toLowerCase())) return;
    onChange([...value, tagFor(next).name]);
  }

  const offered = known.filter(tag => !value.some(picked => picked.toLowerCase() === tag.name.toLowerCase()));
  return <span className="tag-list tag-picker">
    {value.map(picked => <TagChip key={picked} tag={tagFor(picked)} disabled={disabled} onRemove={() => onChange(value.filter(item => item !== picked))} />)}
    <span className="tag-add">
      <input
        id={id}
        className="field-control tag-add-input"
        list={listID}
        value={name}
        onChange={event => setName(event.target.value)}
        onKeyDown={event => { if (event.key === "Enter" && !event.metaKey && !event.ctrlKey) { event.preventDefault(); add(); } }}
        placeholder={t("Добавить метку")}
        maxLength={40}
        disabled={disabled || value.length >= 10}
      />
      <datalist id={listID}>{offered.map(tag => <option key={tag.name} value={tag.name} />)}</datalist>
      <button type="button" className="tag-add-button" onClick={add} disabled={disabled || !name.trim()} aria-label={t("Добавить метку")} title={t("Добавить метку")}>
        <Plus className="size-3.5" aria-hidden="true" />
      </button>
    </span>
  </span>;
}
