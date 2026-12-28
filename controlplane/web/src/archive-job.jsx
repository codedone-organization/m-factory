import React, { useState } from "react";
import { Archive, LoaderCircle } from "lucide-react";
import { Button } from "@/components/ui/button";
import { api, SignedOutError } from "./api.js";
import { t } from "./i18n.js";

// canArchive is true for a finished job (done or cancelled) that is not in the
// archive yet. A job still going, one that failed, or one that needs a person
// has no archive button.
export function canArchive(ticket, archived = false) {
  return !archived && (ticket?.state === "done" || ticket?.state === "cancelled");
}

// ArchiveJobButton puts a finished job in the archive now, without waiting for
// it to age out of the board. The compact form is an icon button for a board card.
export function ArchiveJobButton({ ticketID, compact = false, onDone, onSignedOut }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  async function archive() {
    setBusy(true);
    setError("");
    try {
      await api(`/api/v1/tickets/${encodeURIComponent(ticketID)}/archive`, { method: "POST" });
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
  const icon = busy ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <Archive className="size-3.5" aria-hidden="true" />;
  if (compact) {
    return <>
      <button type="button" className="board-card-archive" onClick={archive} disabled={busy} aria-busy={busy || undefined} title={t("Поместить в архив")} aria-label={t("Поместить в архив")}>{icon}</button>
      {error && <span className="form-error board-card-error" role="alert">{error}</span>}
    </>;
  }
  return <div className="archive-job">
    <Button variant="outline" size="sm" onClick={archive} disabled={busy} aria-busy={busy || undefined}>
      {icon}
      {busy ? t("Перемещение") : t("Поместить в архив")}
    </Button>
    {error && <p className="form-error" role="alert">{error}</p>}
  </div>;
}
