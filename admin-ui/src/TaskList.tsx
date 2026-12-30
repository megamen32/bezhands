import { number, t } from "./i18n";
import TaskOutputView from "./TaskOutputView";
import { shortId } from "./connections";
import { taskOutputStreams } from "./taskOutput";
import { useCallback, useEffect, useRef, useState } from "react";
import { ApiError, cancelCompactTask, getCompactTasks, getTaskReceipt } from "./api";
import { compactTaskDuration, compactTaskStatus, queueContextView, taskReceiptText, type CompactTask, type CompactTaskFilters, type CompactTaskPage, type TaskBucket } from "./compactTasks";
import { formatTimestamp, friendlyActionName } from "./ui/format";
import { ErrorNotice } from "./ui/Primitives";
import "./TaskList.css";

const errorText = (error: unknown) => error instanceof Error ? error.message : t("taskList.could-not-read-tasks");
const chunkSize = 64 * 1024;
function ReceiptView({ id, receipt }: { id: string; receipt: Record<string, unknown> }) {
  const [part, setPart] = useState(0), [raw, setRaw] = useState(false);
  const output = taskReceiptText(receipt), parts = Math.max(1, Math.ceil(output.length / chunkSize));
  const download = () => {
    const url = URL.createObjectURL(new Blob([JSON.stringify(receipt, null, 2)], { type: "application/json" }));
    const anchor = document.createElement("a"); anchor.href = url; anchor.download = id + ".json"; anchor.click(); setTimeout(() => URL.revokeObjectURL(url), 1000);
  };
  return <section className="detail-section">
    <h3>{t("taskList.saved-result")}</h3>
    <pre className="raw-native-box job-full-result">{output ? output.slice(part * chunkSize, (part + 1) * chunkSize) : t("taskList.there-is-no-text-output")}</pre>
    {parts > 1 && <div className="task-receipt-pages"><button type="button" className="text-button" disabled={part === 0} onClick={() => setPart((n) => n - 1)}>{t("taskList.previous-part")}</button><span>{t("taskList.part") + " "}{number(part + 1)}{" " + t("taskList.of") + " "}{number(parts)}</span><button type="button" className="text-button" disabled={part + 1 >= parts} onClick={() => setPart((n) => n + 1)}>{t("taskList.next-part")}</button></div>}
    {taskOutputStreams(receipt).map(stream => <TaskOutputView key={stream} taskId={id} stream={stream} />)}
    <button className="button secondary" type="button" onClick={download}>{t("taskList.download-json-receipt")}</button>
    <button className="text-button" type="button" aria-expanded={raw} onClick={() => setRaw(!raw)}>{raw ? t("taskList.hide-raw-data") : t("taskList.show-raw-data")}</button>
    {raw && <pre className="raw-native-box">{JSON.stringify(receipt, null, 2)}</pre>}
  </section>;
}
export default function TaskList({ initialFilters = {}, initialTaskId = "", compact = false }: { initialFilters?: CompactTaskFilters; initialTaskId?: string; compact?: boolean }) {
  const [filters, setFilters] = useState<CompactTaskFilters>(() => ({ bucket: compact ? "active" : "all", ...initialFilters }));
  const [draft, setDraft] = useState(filters), [revision, setRevision] = useState(0);
  const [search, setSearch] = useState("");
  const [pageKey, setPageKey] = useState<string | null>(null);
  const filtersRef = useRef(filters), pageKeyRef = useRef<string | null>(null);
  filtersRef.current = filters;
  const [page, setPage] = useState<CompactTaskPage | null>(null), [jobs, setJobs] = useState<CompactTask[]>([]);
  const [loading, setLoading] = useState(true), [error, setError] = useState<string | null>(null);
  const [selectedId, setSelectedId] = useState(initialTaskId), [selected, setSelected] = useState<CompactTask | null>(null);
  const [receipt, setReceipt] = useState<Record<string, unknown> | null>(null), [detailLoading, setDetailLoading] = useState(false);
  const [blocked, setBlocked] = useState<Record<string, boolean>>({}), [busy, setBusy] = useState<Record<string, boolean>>({});
  const mutations = useRef(new Set<string>()), loadSequence = useRef(0), detailSequence = useRef(0);
  const metadataSequence = useRef(0), latest = useRef(new Map<string, CompactTask>()), blockedSince = useRef(new Map<string, number>());
  const detailRequest = useRef<AbortController | null>(null), selectedRef = useRef(selectedId);
  selectedRef.current = selectedId;
  const [now, setNow] = useState(Date.now);
  useEffect(() => { const timer = window.setInterval(() => setNow(Date.now()), 1000); return () => window.clearInterval(timer); }, []);
  // All three metadata producers share a monotonic revision cache. Only an
  // actual read begun after a failed POST may remove that task's retry block.
  const remember = useCallback((task: CompactTask, read?: number): CompactTask => {
    const previous = latest.current.get(task.task_id);
    if (previous && previous.revision > task.revision) return previous;
    latest.current.set(task.task_id, task);
    const failed = blockedSince.current.get(task.task_id);
    if (read !== undefined && failed !== undefined && read > failed) {
      blockedSince.current.delete(task.task_id);
      setBlocked((current) => { const next = { ...current }; delete next[task.task_id]; return next; });
    }
    return task;
  }, []);
  const load = useCallback(async (cursor?: string, signal?: AbortSignal) => {
    const requested = filtersRef.current, key = JSON.stringify(requested);
    if (cursor && pageKeyRef.current !== key) return;
    const sequence = ++loadSequence.current, read = ++metadataSequence.current;
    setLoading(true); setError(null);
    try {
      const next = await getCompactTasks({ ...requested, limit: compact ? 20 : 50, ...(cursor ? { cursor } : {}) }, signal);
      if (signal?.aborted || sequence !== loadSequence.current || key !== JSON.stringify(filtersRef.current)) return;
      const tasks = next.tasks.map(task => remember(task, read));
      pageKeyRef.current = key; setPageKey(key); setPage(next);
      setJobs((current) => cursor ? [...new Map([...current, ...tasks].map((task) => [task.task_id, task])).values()] : tasks);
      const matching = tasks.find((task) => task.task_id === selectedRef.current); if (matching) setSelected(matching);
    } catch (failure) { if (!signal?.aborted && sequence === loadSequence.current) setError(errorText(failure)); }
    finally { if (!signal?.aborted && sequence === loadSequence.current) setLoading(false); }
  }, [compact, remember]);
  useEffect(() => { const controller = new AbortController(); void load(undefined, controller.signal); return () => controller.abort(); }, [load, revision, filters]);
  const open = useCallback(async (id: string, known: CompactTask | null = null) => {
    detailRequest.current?.abort(); const controller = new AbortController(); detailRequest.current = controller;
    const sequence = ++detailSequence.current;
    selectedRef.current = id;
    setSelectedId(id); setSelected(known ? remember(known) : latest.current.get(id) ?? null); setReceipt(null); setDetailLoading(true); setError(null);
    const read = known ? undefined : ++metadataSequence.current;
    const metadata = known ? Promise.resolve(known) : getCompactTasks({ task_id: id, limit: 1 }, controller.signal).then((body) => body.tasks.find(task => task.task_id === id) ?? null);
    const results = await Promise.allSettled([getTaskReceipt(id, controller.signal), metadata]);
    if (controller.signal.aborted || sequence !== detailSequence.current) return;
    const [detail, meta] = results;
    if (detail.status === "fulfilled") setReceipt(detail.value); else setError(errorText(detail.reason));
    if (meta.status === "fulfilled" && meta.value) {
      const task = remember(meta.value, read);
      setSelected(task);
      setJobs(current => current.map(item => item.task_id === id ? task : item));
    }
    setDetailLoading(false);
  }, [remember]);
  useEffect(() => { if (initialTaskId) void open(initialTaskId); return () => { detailRequest.current?.abort(); detailSequence.current += 1; }; }, [initialTaskId, open]);
  const cancel = async (task: CompactTask) => {
    if (!task.cancel.supported || blockedSince.current.has(task.task_id) || mutations.current.has(task.task_id)) return;
    mutations.current.add(task.task_id); setBusy((current) => ({ ...current, [task.task_id]: true })); setError(null);
    try {
      const result = remember(await cancelCompactTask(task.task_id, task.revision));
      setJobs((current) => current.map((item) => item.task_id === task.task_id ? result : item));
      if (selectedRef.current === task.task_id) setSelected(result);
      // The mutation can move a row to a different bucket; the new first page
      // supplies both the rows and all totals for the current filters.
      pageKeyRef.current = null; setPageKey(null);
      await load();
    } catch (failure) {
      blockedSince.current.set(task.task_id, ++metadataSequence.current);
      setBlocked((current) => ({ ...current, [task.task_id]: true }));
      setError(failure instanceof ApiError && failure.status === 412 ? t("taskList.this-task-changed-in-another") : t("taskList.the-stop-result-was-not"));
    } finally { mutations.current.delete(task.task_id); setBusy((current) => ({ ...current, [task.task_id]: false })); }
  };
  const cancelButton = (task: CompactTask) => task.cancel.supported ? <button className="text-button task-cancel" type="button" aria-label={t("taskList.stop-task") + task.task_id} disabled={busy[task.task_id] || blocked[task.task_id] || loading} onClick={() => void cancel(task)}>{busy[task.task_id] ? t("taskList.requesting-a-stop") : t("taskList.stop")}</button> : null;
  const count = (n: number | null | undefined) => n == null ? t("taskList.no-data") : n;
  const pageCurrent = pageKey === JSON.stringify(filters);
  const needle = search.trim().toLocaleLowerCase();
  const visibleJobs = needle ? jobs.filter(task => [task.tool_name, friendlyActionName(task.tool_name), task.task_id, task.target].some(value => value.toLocaleLowerCase().includes(needle))) : jobs;
  return <div className={compact ? "task-list task-list-compact" : "task-list"}>
    {compact ? <ErrorNotice message={error} /> : <><div className="task-list-heading">
      <div className="task-counts" aria-label={t("taskList.task-counts")}><span>{t("taskList.active") + " "}{count(page?.coverage.active)}</span><span>{t("taskList.queued") + " "}{count(page?.coverage.queued)}</span><span>{t("taskList.history") + " "}{count(page?.coverage.history)}</span></div>
      <button className="button secondary" type="button" aria-label={t("taskList.refresh-tasks")} disabled={loading} onClick={() => { setRevision((n) => n + 1); if (selectedRef.current) void open(selectedRef.current); }}>{loading ? t("taskList.refreshing") : t("taskList.refresh-tasks")}</button>
    </div>
    {page && <p className="muted-help">{!pageCurrent && t("taskList.previous-snapshot")}{t("taskList.showing") + " "}{number(jobs.length)}{" " + t("taskList.of") + " "}{number(page.total)}. {page.coverage.scope === "node_task_ledger" ? t("taskList.history-for-this-node") : t("taskList.history-scope-not-confirmed")} {page.observed_at ? t("taskList.snapshot") + " " + formatTimestamp(page.observed_at) + "." : ""} {!page.coverage.complete && t("taskList.history-completeness-not-confirmed")} {!!page.coverage.unknown_machine_total && t("taskList.for") + " " + number(page.coverage.unknown_machine_total) + " " + t("taskList.tasks-the-machine-that-ran")}</p>}
    <ErrorNotice message={error} /></>}
    {!compact && <form className="task-filters" aria-label={t("taskList.task-filters")} onSubmit={(event) => { event.preventDefault(); const next = { ...draft }; filtersRef.current = next; setFilters(next); }}>
      <label>{t("taskList.client")}<input aria-label={t("taskList.client-id")} value={draft.client_id ?? ""} onChange={(event) => setDraft({ ...draft, client_id: event.target.value })} /></label>
      <label>{t("taskList.machine")}<input aria-label={t("taskList.machine-id")} value={draft.machine_id ?? ""} onChange={(event) => setDraft({ ...draft, machine_id: event.target.value })} /></label>
      <label>PID<input aria-label={t("taskList.process-id")} inputMode="numeric" value={draft.pid ?? ""} onChange={(event) => setDraft({ ...draft, pid: event.target.value })} /></label>
      <label>{t("taskList.target")}<input aria-label={t("taskList.exact-task-target")} value={draft.target ?? ""} onChange={(event) => setDraft({ ...draft, target: event.target.value })} /></label>
      <label>{t("taskList.section")}<select aria-label={t("taskList.task-section")} value={draft.bucket ?? "all"} onChange={(event) => setDraft({ ...draft, bucket: event.target.value as TaskBucket })}><option value="all">{t("taskList.all-tasks")}</option><option value="active">{t("taskList.active-2")}</option><option value="queued">{t("taskList.queue")}</option><option value="history">{t("taskList.history-2")}</option></select></label>
      <label>{t("taskList.status")}<select aria-label={t("taskList.task-status")} value={draft.status ?? ""} onChange={(event) => setDraft({ ...draft, status: event.target.value })}><option value="">{t("taskList.any")}</option><option value="running">{t("taskList.running")}</option><option value="cancel_requested">{t("taskList.stop-requested")}</option><option value="completed">{t("taskList.completed")}</option><option value="failed">{t("taskList.error")}</option><option value="cancelled">{t("taskList.stopped")}</option></select></label>
      <button className="button secondary" type="submit" disabled={loading}>{t("taskList.apply-filters")}</button>
    </form>}
    <section className={"job-native-layout " + (selectedId ? "has-detail" : "")}>
      <article className="card job-native-list">
        {!compact && <label className="muted-help">{t("taskList.search-loaded-tasks")}<input aria-label={t("taskList.search-loaded-tasks")} placeholder={t("taskList.tool-name-or-id")} value={search} onChange={event => setSearch(event.target.value)} /></label>}
        {needle && <p className="muted-help">{t("taskList.found") + " "}{number(visibleJobs.length)}{" " + t("taskList.of") + " "}{number(jobs.length)}{" " + t("taskList.loaded-tasks-search-does-not")}</p>}
        <div className="compact-list">{visibleJobs.map((task) => <div key={task.task_id} className="task-row-with-actions">
          <button type="button" className={"job-native-row " + (selectedId === task.task_id ? "selected" : "")} aria-label={t("taskList.open-task") + task.task_id} onClick={() => void open(task.task_id, task)}>
            <span className={"job-state job-" + task.status}>{compactTaskStatus(task)}</span>
            <span className="job-native-main"><strong>{friendlyActionName(task.tool_name)}</strong><span>{task.caller.connection_name || task.caller.client_id || t("taskList.client-no-data")}</span>{task.caller.connection_id && <code>{shortId(task.caller.connection_id)}</code>}<small>{t("taskList.profile") + " "}{task.caller.profile_name || task.caller.profile_id || t("taskList.no-data")} · {compactTaskDuration(task, now)}</small><code>{task.target}</code><small>{t("taskList.machine-2") + " "}{task.machine_id ?? t("taskList.not-recorded")}{" " + t("taskList.queued-since") + " "}{formatTimestamp(task.queued_at ?? task.created_at)}</small>{(task.status === "queued" || task.status === "queued_offline") && <><small>{queueContextView(task).initiator}{" " + t("taskList.session") + " "}{queueContextView(task).session}</small>{task.caller.client_id && task.caller.connection_name && <small>{t("taskList.client-2") + " "}{task.caller.client_id}</small>}<small>{t("taskList.purpose") + " "}{queueContextView(task).purpose}{" " + t("taskList.operation-class") + " "}{queueContextView(task).operationClass}{" " + t("taskList.deadline") + " "}{queueContextView(task).deadline}</small></>}</span>
          </button>{cancelButton(task)}
        </div>)}</div>
        {loading && !page && <p className="muted-help">{t("taskList.reading")}</p>}
        {!loading && jobs.length === 0 && !error && <p className="muted-help">{compact ? t("taskList.nothing-is-running-right-now") : page?.coverage.complete ? t("taskList.no-tasks-match-these-filters") : t("taskList.there-is-no-confirmed-task")}</p>}
        {page?.next_cursor && <div className="load-more-row"><button className="button secondary" type="button" disabled={loading || !pageCurrent} onClick={() => void load(page.next_cursor!)}>{t("taskList.show-more")}</button></div>}
      </article>
      {selectedId && <aside className="card job-detail-pane"><div className="card-heading"><h2 className="job-detail-heading">{selectedId}</h2><button className="text-button" type="button" onClick={() => { detailRequest.current?.abort(); detailSequence.current += 1; selectedRef.current = ""; setSelectedId(""); setSelected(null); setReceipt(null); }}>{t("taskList.close")}</button></div>
        {selected && <dl className="detail-facts"><div><dt>{t("taskList.status-2")}</dt><dd>{compactTaskStatus(selected)}</dd></div><div><dt>{t("taskList.client")}</dt><dd>{selected.caller.client_id ?? t("taskList.not-recorded-2")}</dd></div><div><dt>{t("taskList.profile-2")}</dt><dd>{selected.caller.profile_id ?? t("taskList.not-recorded-2")}</dd></div><div><dt>{t("taskList.machine-that-ran-the-task")}</dt><dd>{selected.machine_id ?? t("taskList.not-recorded")}</dd></div><div><dt>{t("taskList.target")}</dt><dd><code>{selected.target}</code></dd></div><div><dt>{t("taskList.queued-2")}</dt><dd>{formatTimestamp(selected.queued_at ?? selected.created_at)}</dd></div><div><dt>{t("taskList.start")}</dt><dd>{selected.started_at ? formatTimestamp(selected.started_at) : t("taskList.not-started-yet")}</dd></div><div><dt>{t("taskList.end")}</dt><dd>{selected.completed_at ? formatTimestamp(selected.completed_at) : t("taskList.not-confirmed")}</dd></div><div><dt>{t("taskList.duration")}</dt><dd>{compactTaskDuration(selected, now)}</dd></div></dl>}
        {selected && <dl className="detail-facts">
          <div><dt>{t("taskList.initiator-source")}</dt><dd>{queueContextView(selected).initiator}</dd></div>
          <div><dt>{t("taskList.purpose-2")}</dt><dd>{queueContextView(selected).purpose}</dd></div>
          <div><dt>{t("taskList.operation-class-2")}</dt><dd>{queueContextView(selected).operationClass}</dd></div>
          <div><dt>{t("taskList.deadline-2")}</dt><dd>{queueContextView(selected).deadline}</dd></div>
          <div><dt>{t("taskList.started-by")}</dt><dd>{selected.caller.connection_name || t("taskList.name-not-recorded")} · {selected.caller.connection_id || t("taskList.unknown-connection")}</dd></div>
          <div><dt>{t("taskList.profile-at-start")}</dt><dd>{selected.caller.profile_name || t("taskList.name-not-recorded")}{!!selected.caller.profile_version && ` · v${selected.caller.profile_version}`}</dd></div>
          <div><dt>{t("taskList.client-session")}</dt><dd>{queueContextView(selected).session}</dd></div>
          <div><dt>{t("taskList.process")}</dt><dd>{selected.caller.pid && selected.caller.process_started_at_ms ? `PID ${selected.caller.pid} · ${new Date(selected.caller.process_started_at_ms).toISOString()}` : t("taskList.no-data")}</dd></div>
        </dl>}
        {detailLoading ? <p role="status">{t("taskList.loading-the-original-receipt")}</p> : receipt && <ReceiptView key={selectedId} id={selectedId} receipt={receipt} />}
      </aside>}
    </section>
  </div>;
}
