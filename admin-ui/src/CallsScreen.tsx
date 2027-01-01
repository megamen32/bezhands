import { locale, number, t, type MessageKey } from "./i18n";
import { useCallback, useEffect, useRef, useState } from "react";
import type { FormEvent } from "react";
import { ErrorNotice, PageHeader } from "./ui/Primitives";
import { getTaskReceipt } from "./api";
import { answerText, callerOf, callsQuery, callStates, filterFromHash, noFilter, outcomeClass, readCalls, type Call, type CallMachine, type CallsFilter, type CallsPage } from "./calls";
import "./ActivityScreen.css";
import "./CallsScreen.css";

const problems: Partial<Record<string, MessageKey>> = {
  offline: "callLog.offline",
  no_answer: "callLog.no-answer",
  needs_update: "callLog.needs-update",
  journal_off: "callLog.journal-off",
};

const dateLabel = (value: number) => new Intl.DateTimeFormat(locale(), { day: "2-digit", month: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit" }).format(value);
const decimal = (value: number) => number(value, { minimumFractionDigits: 1, maximumFractionDigits: 1 });
function durationLabel(ms?: number): string {
  if (ms === undefined) return "";
  if (ms < 1000) return t("units.ms", { value: ms });
  return ms < 60000 ? t("units.seconds", { value: decimal(ms / 1000) }) : t("units.minutes", { value: decimal(ms / 60000) });
}
function sizeLabel(bytes?: number): string {
  if (bytes === undefined) return "";
  if (bytes < 1024) return t("units.bytes", { value: bytes });
  if (bytes < 1 << 20) return t("units.kib", { value: Math.round(bytes / 1024) });
  return bytes < 1 << 30 ? t("units.mib", { value: decimal(bytes / (1 << 20)) }) : t("units.gib", { value: decimal(bytes / (1 << 30)) });
}
const chatOf = (call: Call) => call.session ? t("callLog.chat", { id: call.session.slice(0, 8) }) : "";

function CallDetail({ call, onFilter, onClose }: { call: Call; onFilter: (next: Partial<CallsFilter>) => void; onClose: () => void }) {
  const [full, setFull] = useState<{ id: string; value: unknown } | null>(null);
  const [error, setError] = useState<string | null>(null);
  useEffect(() => {
    const controller = new AbortController();
    setError(null);
    fetch("/admin/api/calls?" + new URLSearchParams({ id: call.id, machine: call.machine }), { credentials: "same-origin", signal: controller.signal })
      .then((response) => response.json() as Promise<CallsPage>)
      .then((page) => { if (page.calls?.[0]) setFull({ id: call.id, value: page.calls[0].arguments }); else setError(t("callLog.full-unavailable")); })
      .catch((caught: Error) => { if (caught.name !== "AbortError") setError(t("callLog.full-unavailable")); });
    return () => controller.abort();
  }, [call.id, call.machine]);
  const args = (full?.id === call.id ? full.value : call.arguments) as Record<string, unknown> | undefined;
  const command = call.tool === "shell_exec" && typeof args?.cmd === "string" ? args.cmd : JSON.stringify(args ?? {}, null, 2);
  return <aside className="card activity-detail" aria-label={t("callLog.details")}>
    <div className="activity-detail-top"><span className={"activity-pill " + outcomeClass(call)}>{callStates[call.state] ?? call.state}</span><button className="text-button" type="button" onClick={onClose}>{t("nav.close")}</button></div>
    <h2>{call.tool === "shell_exec" ? t("callLog.command") : call.tool}</h2>
    <pre className="calls-command">{command}</pre>
    {call.answer === "kept" && <CallAnswer id={call.id} failed={call.state === "failed"} />}
    <button className="button secondary" type="button" onClick={() => { void navigator.clipboard?.writeText(command); }}>{t("callLog.copy-command")}</button>
    {error && <p role="alert" className="muted-help">{error}</p>}
    {!!call.shortened_bytes && <p className="muted-help">{t("callLog.shortened", { size: sizeLabel(call.shortened_bytes) })}</p>}
    <dl className="activity-facts">
      <div><dt>{t("operations.actor")}</dt><dd>{call.connection ? <a href={"#clients?client=" + encodeURIComponent(call.connection)} title={t("callLog.open-connection")}>{callerOf(call)}</a> : callerOf(call)} {call.connection && <button className="text-button" type="button" onClick={() => onFilter({ connection: call.connection })}>{t("callLog.only-connection")}</button>}</dd></div>
      {call.session && <div><dt>{t("callLog.reported-chat")}</dt><dd>{call.session} <button className="text-button" type="button" onClick={() => onFilter({ session: call.session })}>{t("callLog.only-chat")}</button></dd></div>}
      <div><dt>{t("callLog.where")}</dt><dd>{call.machine_title || call.machine}{call.target.startsWith("mcp:") ? t("callLog.mcp-target", { name: call.target.split(":").at(-1) ?? "" }) : ""}</dd></div>
      <div><dt>{t("operations.when")}</dt><dd>{dateLabel(call.at)}</dd></div>
      {call.duration_ms !== undefined && <div><dt>{t("callLog.duration")}</dt><dd>{durationLabel(call.duration_ms)}</dd></div>}
      {call.exit_code !== undefined && <div><dt>{t("callLog.exit-code")}</dt><dd>{call.exit_code}</dd></div>}
      {call.error && <div><dt>{t("format.error")}</dt><dd>{call.error}</dd></div>}
      {call.answer_bytes !== undefined && <div><dt>{t("callLog.answer-size")}</dt><dd>{call.answer === "deleted" ? t("callLog.answer-expired", { size: sizeLabel(call.answer_bytes) }) : sizeLabel(call.answer_bytes)}</dd></div>}
    </dl>
  </aside>;
}

/** What the machine answered, read from the same record the agent reads. */
function CallAnswer({ id, failed }: { id: string; failed: boolean }) {
  const [text, setText] = useState<string | null>(null);
  useEffect(() => {
    const controller = new AbortController();
    setText(null);
    getTaskReceipt(id, controller.signal).then((receipt) => setText(answerText(receipt) || t("callLog.answer-empty")))
      .catch((caught: Error) => { if (caught.name !== "AbortError") setText(t("callLog.answer-unavailable")); });
    return () => controller.abort();
  }, [id]);
  return <section aria-label={t("callLog.machine-answer")}><h3>{failed ? t("callLog.why-failed") : t("callLog.answer")}</h3><pre className="calls-command">{text ?? t("callLog.reading")}</pre></section>;
}

export default function CallsScreen() {
  const [filter, setFilter] = useState<CallsFilter>(() => filterFromHash(window.location.hash));
  const [search, setSearch] = useState(filter.q);
  const [calls, setCalls] = useState<Call[]>([]);
  const [machines, setMachines] = useState<CallMachine[]>([]);
  const [cursor, setCursor] = useState("");
  const [selected, setSelected] = useState<Call | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const generation = useRef(0);

  const load = useCallback(async (from: string, signal?: AbortSignal) => {
    const current = ++generation.current;
    setLoading(true); setError(null);
    try {
      const page = await readCalls(filter, { cursor: from, signal });
      if (current !== generation.current) return;
      setCalls((shown) => from ? [...shown, ...(page.calls ?? [])] : page.calls ?? []);
      setCursor(page.next_cursor ?? "");
      // Later pages ask only the machines that still have older calls.
      setMachines((known) => {
        const answered = page.machines ?? [];
        return from ? known.map((entry) => answered.find((next) => next.machine === entry.machine) ?? entry) : answered;
      });
    } catch (caught) {
      if (current === generation.current && (caught as Error).name !== "AbortError") setError(caught instanceof Error ? caught.message : t("callLog.log-unavailable"));
    } finally { if (current === generation.current) setLoading(false); }
  }, [filter]);
  useEffect(() => {
    const controller = new AbortController();
    void load("", controller.signal);
    return () => { controller.abort(); generation.current++; };
  }, [load]);

  const change = (next: Partial<CallsFilter>) => {
    const value = { ...filter, ...next }, query = callsQuery(value).toString();
    setSelected(null); setFilter(value);
    window.history.replaceState(null, "", "#calls" + (query ? "?" + query : ""));
  };
  const shownName = calls.find((call) => call.connection === filter.connection)?.connection_name;
  const silent = machines.filter((entry) => entry.problem || entry.off);
  const kept = machines.filter((entry) => entry.limit_bytes);
  const titleOf = (name: string) => machines.find((entry) => entry.machine === name)?.title || name;
  const filtered = JSON.stringify(filter) !== JSON.stringify(noFilter);
  return <div className="page-shell activity-page">
    <PageHeader title={t("nav.commands")} description={t("callLog.description")}
      actions={<button className="button secondary" type="button" onClick={() => void load("")} disabled={loading}>{loading ? t("callLog.reading") : t("operations.refresh")}</button>} />
    <div className="activity-controls card">
      <form className="activity-search" onSubmit={(event: FormEvent) => { event.preventDefault(); change({ q: search.trim() }); }}>
        <input aria-label={t("callLog.search")} value={search} onChange={(event) => setSearch(event.target.value)} placeholder={t("callLog.search-hint")} />
        <button className="button primary" type="submit">{t("audit.find")}</button>
        {filtered && <button className="button secondary" type="button" onClick={() => { setSearch(""); change(noFilter); }}>{t("audit.reset")}</button>}
      </form>
      <div className="activity-control-line">
        <label>{t("callLog.machine")} <select value={filter.machine} onChange={(event) => change({ machine: event.target.value })}>
          <option value="">{t("callLog.all")}</option>
          {[...new Set([...machines.map((entry) => entry.machine), filter.machine])].filter(Boolean).map((name) => <option key={name} value={name}>{titleOf(name)}</option>)}
        </select></label>
        <label className="activity-live"><input type="checkbox" checked={filter.failed} onChange={(event) => change({ failed: event.target.checked })} /> {t("callLog.failed-only")}</label>
      </div>
      {(filter.connection || filter.session) && <p className="muted-help">{filter.session ? t("callLog.one-chat") : <>{shownName ? t("callLog.named-connection", { name: shownName }) : t("callLog.one-connection")} <a href={"#clients?client=" + encodeURIComponent(filter.connection)}>{t("callLog.open-connection")}</a></>} {t("callLog.reset-filters")}</p>}
    </div>
    <ErrorNotice message={error} />
    {silent.map((entry) => <p className="calls-silent" role="status" key={entry.machine}><strong>{entry.title || entry.machine}</strong>: {t(problems[entry.problem || "journal_off"] ?? "callLog.unread")}</p>)}
    <div className={selected ? "activity-content has-detail" : "activity-content"}>
      <section className="card activity-visual">
        <div className="calls-rows">
          {calls.map((call) => <button key={call.machine + call.id} type="button" className={"calls-row" + (selected?.id === call.id ? " active" : "")} onClick={() => setSelected(call)}>
            <span className={"activity-dot " + outcomeClass(call)} title={callStates[call.state] ?? call.state} />
            <span className="calls-main"><code>{call.tool === "shell_exec" ? call.request : call.tool + " " + call.request}</code>
              <small>{[callerOf(call), call.machine_title || call.machine, chatOf(call)].filter(Boolean).join(" · ")}</small></span>
            <span className="calls-side"><time>{dateLabel(call.at)}</time>
              <small>{[call.state === "completed" ? "" : callStates[call.state] ?? call.state, call.exit_code ? t("callLog.exit-code-short", { code: call.exit_code }) : "", durationLabel(call.duration_ms)].filter(Boolean).join(" · ")}</small></span>
          </button>)}
          {!calls.length && !error && <div className="activity-empty">{loading ? t("callLog.querying-machines") : t("callLog.empty")}</div>}
        </div>
        <div className="activity-footer"><span>{kept.map((entry) => t(entry.lost ? "callLog.machine-retained-lost" : "callLog.machine-retained", { machine: entry.title || entry.machine, used: sizeLabel(entry.bytes ?? 0), limit: sizeLabel(entry.limit_bytes), lost: entry.lost ?? 0 })).join(" · ")}</span>
          {cursor && <button className="button secondary" type="button" disabled={loading} onClick={() => void load(cursor)}>{t("callLog.older")}</button>}</div>
      </section>
      {selected && <CallDetail call={selected} onFilter={change} onClose={() => setSelected(null)} />}
    </div>
  </div>;
}
