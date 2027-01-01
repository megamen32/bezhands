import { useCallback, useEffect, useState } from "react";
import { cancelWaitingCommands, getWaitingCommands, type WaitingCommands as Waiting } from "./api";
import { locale, t, type MessageKey } from "./i18n";
import V2Dialog from "./V2Dialog";

const commands = (n: number) => t(`waiting.commands-${new Intl.PluralRules(locale()).select(n)}` as MessageKey, { n });

/** Commands that this machine has not taken yet. Shown only while there are any. */
export default function WaitingCommands({ target, machine }: { target: string; machine: string }) {
  const [state, setState] = useState<Waiting | null>(null);
  const [asking, setAsking] = useState(false), [busy, setBusy] = useState(false);
  const [cancelled, setCancelled] = useState<number | null>(null), [error, setError] = useState("");
  const load = useCallback(async (signal?: AbortSignal) => {
    try { const next = await getWaitingCommands(target, signal); if (!signal?.aborted) setState(next); }
    catch { if (!signal?.aborted) setState(null); }
  }, [target]);
  useEffect(() => { const controller = new AbortController(); void load(controller.signal); return () => controller.abort(); }, [load]);
  const cancel = async () => {
    if (!state || busy) return;
    setBusy(true); setError("");
    try {
      setCancelled(await cancelWaitingCommands(target, state.observed_at));
      setAsking(false);
      await load();
    } catch (failure) { setError(failure instanceof Error ? failure.message : t("api.cancellation-not-confirmed")); }
    finally { setBusy(false); }
  };
  if (!state?.waiting && cancelled === null) return null;
  return <section className="v2-card" aria-label={t("waiting.queue")}>
    {cancelled !== null && <p className="v2-muted" role="status">{t("waiting.cancelled", { commands: commands(cancelled) })}</p>}
    {!!state?.waiting && <div className="v2-card-heading"><p>{t("waiting.waiting-for-machine", { commands: commands(state.waiting) })}</p>
      <button type="button" className="v2-button" onClick={() => { setCancelled(null); setError(""); setAsking(true); }}>{t("waiting.cancel-all-not-started")}</button></div>}
    {asking && state && <V2Dialog title={t("waiting.cancel-title", { commands: commands(state.waiting) })} busy={busy} onClose={() => setAsking(false)}>
      <p>{t("waiting.explanation", { machine })}</p>
      {error && <p className="v2-error" role="alert">{error}</p>}
      <div className="button-row"><button type="button" className="v2-button" disabled={busy} onClick={() => setAsking(false)}>{t("waiting.keep")}</button><button type="button" className="button danger" disabled={busy} onClick={() => void cancel()}>{busy ? t("waiting.cancelling") : t("waiting.cancel-commands")}</button></div>
    </V2Dialog>}
  </section>;
}
