import { useCallback, useEffect, useState } from "react";
import { cancelWaitingCommands, getWaitingCommands, type WaitingCommands as Waiting } from "./api";
import V2Dialog from "./V2Dialog";

const commands = (n: number) => {
  const ten = n % 10, hundred = n % 100;
  return `${n} ${ten === 1 && hundred !== 11 ? "команда" : ten >= 2 && ten <= 4 && (hundred < 12 || hundred > 14) ? "команды" : "команд"}`;
};

/** Commands that this machine has not taken yet. Shown only while there are any. */
export default function WaitingCommands({ target, machine }: { target: string; machine: string }) {
  const [state, setState] = useState<Waiting | null>(null);
  const [asking, setAsking] = useState(false), [busy, setBusy] = useState(false);
  const [note, setNote] = useState(""), [error, setError] = useState("");
  const load = useCallback(async (signal?: AbortSignal) => {
    try { const next = await getWaitingCommands(target, signal); if (!signal?.aborted) setState(next); }
    catch { if (!signal?.aborted) setState(null); }
  }, [target]);
  useEffect(() => { const controller = new AbortController(); void load(controller.signal); return () => controller.abort(); }, [load]);
  const cancel = async () => {
    if (!state || busy) return;
    setBusy(true); setError("");
    try {
      const cancelled = await cancelWaitingCommands(target, state.observed_at);
      setNote(`Отменено: ${commands(cancelled)}. Они не выполнялись.`);
      setAsking(false);
      await load();
    } catch (failure) { setError(failure instanceof Error ? failure.message : "Отмена не подтверждена."); }
    finally { setBusy(false); }
  };
  if (!state?.waiting && !note) return null;
  return <section className="v2-card" aria-label="Команды в очереди">
    {note && <p className="v2-muted" role="status">{note}</p>}
    {!!state?.waiting && <div className="v2-card-heading"><p>Ждут машину: {commands(state.waiting)}. Они выполнятся, когда она их возьмёт.</p>
      <button type="button" className="v2-button" onClick={() => { setNote(""); setError(""); setAsking(true); }}>Отменить все не начатые</button></div>}
    {asking && state && <V2Dialog title={`Отменить: ${commands(state.waiting)}?`} busy={busy} onClose={() => setAsking(false)}>
      <p>Команды для «{machine}», которые ещё не начались, не выполнятся. Их авторы увидят, что команда не выполнялась. Начатые продолжат работу.</p>
      {error && <p className="v2-error" role="alert">{error}</p>}
      <div className="button-row"><button type="button" className="v2-button" disabled={busy} onClick={() => setAsking(false)}>Оставить</button><button type="button" className="button danger" disabled={busy} onClick={() => void cancel()}>{busy ? "Отменяем…" : "Отменить команды"}</button></div>
    </V2Dialog>}
  </section>;
}
