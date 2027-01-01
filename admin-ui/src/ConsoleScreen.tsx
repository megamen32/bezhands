import { locale, t } from "./i18n";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { ErrorNotice, PageHeader, StatusBadge } from "./ui/Primitives";
import "./ConsoleScreen.css";

type ConsoleEntry = { time: string; level: "error" | "warn" | "info" | "debug"; message: string; unit: string };
type ConsoleResponse = { entries: ConsoleEntry[]; unit: string; namespace?: string; status?: string; count: number };
type LogLevel = "all" | ConsoleEntry["level"];

function displayTime(time: string | number) {
  const date = new Date(time);
  return !Number.isNaN(date.getTime()) ? date.toLocaleTimeString(locale()) : "—";
}

export default function ConsoleScreen() {
  const [entries, setEntries] = useState<ConsoleEntry[]>([]);
  const [level, setLevel] = useState<LogLevel>("all");
  const [search, setSearch] = useState("");
  const [follow, setFollow] = useState(true);
  const [live, setLive] = useState(true);
  const [unit, setUnit] = useState<string | null>(null);
  const [partial, setPartial] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [updated, setUpdated] = useState<number | null>(null);
  const logRef = useRef<HTMLDivElement | null>(null);
  const pinned = useRef(true);
  const generation = useRef(0);

  const load = useCallback(async (signal?: AbortSignal) => {
    const ticket = ++generation.current;
    try {
      const response = await fetch("/admin/api/console?limit=500", { credentials: "same-origin", signal });
      if (!response.ok) throw new Error(response.status === 404
        ? t("console.unsupported")
        : t("console.history-http", { status: response.status }));
      const data = await response.json() as ConsoleResponse;
      if (ticket !== generation.current || signal?.aborted) return;
      setEntries(Array.isArray(data.entries) ? data.entries : []);
      if (typeof data.unit === "string") setUnit(data.unit + (data.namespace ? ` · ${data.namespace}` : ""));
      setPartial(data.status === "partial");
      setUpdated(Date.now());
      setError(null);
    } catch (caught) {
      if (ticket === generation.current && !signal?.aborted && (caught as Error).name !== "AbortError") {
        setError(caught instanceof Error ? caught.message : t("console.read-failed"));
      }
    } finally {
      if (ticket === generation.current && !signal?.aborted) setLoading(false);
    }
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    void load(controller.signal);
    if (!live) return () => { controller.abort(); generation.current++; };
    const interval = window.setInterval(() => void load(controller.signal), 5000);
    return () => { clearInterval(interval); controller.abort(); generation.current++; };
  }, [load, live]);

  const filtered = useMemo(() => entries.filter((entry) =>
    (level === "all" || entry.level === level) &&
    (!search.trim() || (entry.message + " " + entry.time + " " + entry.level).toLowerCase().includes(search.toLowerCase().trim()))
  ), [entries, level, search]);

  useEffect(() => {
    if (follow && pinned.current && logRef.current) logRef.current.scrollTop = logRef.current.scrollHeight;
  }, [filtered, follow]);

  return <div className="page-shell console-page">
    <PageHeader title={t("nav.application-logs")}
      description={t("console.description")}
      actions={<StatusBadge state={error ? "error" : "ready"}>{loading ? t("secrets.loading") : live ? t("console.live") : t("console.live-off")}</StatusBadge>} />
    <div className="console-toolbar card">
      <label>{t("console.level")}<select aria-label={t("console.log-level")} value={level} onChange={(event) => setLevel(event.target.value as LogLevel)}>
        <option value="all">{t("console.all-levels")}</option><option value="error">{t("console.errors")}</option><option value="warn">{t("console.warnings")}</option><option value="info">{t("console.information")}</option><option value="debug">{t("console.debug")}</option>
      </select></label>
      <label className="console-search">{t("console.search")}<input aria-label={t("console.search-label")} value={search} onChange={(event) => setSearch(event.target.value)} placeholder={t("console.search-hint")} /></label>
      <label className="console-check"><input type="checkbox" checked={follow} onChange={(event) => { setFollow(event.target.checked); pinned.current = true; }} /> {t("console.follow")}</label>
      <label className="console-check"><input type="checkbox" checked={live} onChange={(event) => setLive(event.target.checked)} /> {t("console.auto-refresh")}</label>
      <button className="button secondary" type="button" onClick={() => void load()}>{t("operations.refresh")}</button>
    </div>
    <div className="console-meta"><span>{error ? t("console.source-unavailable") : unit ?? t("console.no-source")}</span><span>{t("console.counts", { shown: filtered.length, total: entries.length })}{partial ? " · " + t("console.partial") : ""}</span><span>{updated ? t("console.updated", { time: displayTime(updated) }) : t("console.no-updates")}</span></div>
    <ErrorNotice message={error} />
    <section className="console-terminal card" aria-label={t("console.label")}>
      <div className="console-terminal-title"><span className="console-lights" aria-hidden="true"><i /><i /><i /></span> {t("console.title")}</div>
      <div className="console-lines" role="log" aria-live="off" ref={logRef} onScroll={() => {
        const box = logRef.current;
        if (box) pinned.current = box.scrollHeight - box.scrollTop - box.clientHeight < 36;
      }}>
        {filtered.map((entry, index) => <div key={index + ":" + entry.time + ":" + entry.message} className="console-line">
          <time title={entry.time}>{displayTime(entry.time)}</time>
          <span className={"console-level " + entry.level}>{t(`console.level-${entry.level}`)}</span>
          <span className="console-message">{entry.message}</span>
          <button className="console-copy" title={t("console.copy-message")} aria-label={t("console.copy-line", { line: index + 1 })} type="button"
            onClick={() => { void navigator.clipboard?.writeText(entry.message); }}>{t("secretReveal.copy")}</button>
        </div>)}
        {!filtered.length && <div className="console-empty">{error ? t("console.load-failed") : loading ? t("console.reading") : t("console.empty")}</div>}
      </div>
    </section>
    <p className="muted-help">{t("console.about")}</p>
  </div>;
}
