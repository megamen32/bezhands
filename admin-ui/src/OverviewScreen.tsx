import { number, t } from "./i18n";
import { useCallback, useEffect, useMemo, useState } from "react";
import { ErrorNotice, PageHeader, StatusBadge } from "./ui/Primitives";
import { formatServerLastSeen, formatTimestamp, friendlyActionName, friendlyServerName, hasServerLastSeen, jobStatusLabel, serverRowQualifier, serverStatusLabel } from "./ui/format";

type Server = {
  server_id?: string;
  name?: string;
  status?: string;
  kind?: string;
  last_seen?: string | number;
  meta?: Record<string, unknown>;
};

type Job = {
  job_id?: string;
  status?: string;
  tool_name?: string;
  command?: string;
  arguments_preview?: string;
  result_preview?: string;
  error_preview?: string;
  created_at?: number | string;
};

type Overview = {
  server_counts?: { online?: number; offline?: number; stale?: number; failed?: number };
  client_count?: number;
  servers?: Server[];
  jobs?: { recent?: Job[]; queued?: Job[]; background?: Job[]; count?: number };
  build?: { build_version?: string | number; git_commit?: string };
  shell_builds?: { versions?: Record<string, number> };
  update?: { current?: { status?: string }; last_result?: { status?: string; message?: string } | null };
  now_fmt?: string;
  hub_public_url?: string;
  public_origin?: string;
};

async function requestOverview(signal?: AbortSignal): Promise<Overview> {
  const response = await fetch("/admin/api/overview?limit=24", { credentials: "same-origin", signal, headers: { Accept: "application/json" } });
  if (!response.ok) throw new Error(t("systemOverview.health-http", { status: response.status }));
  return response.json() as Promise<Overview>;
}

export default function OverviewScreen() {
  const [overview, setOverview] = useState<Overview | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [refreshing, setRefreshing] = useState(true);
  const [updating, setUpdating] = useState(false);

  const refresh = useCallback(async (signal?: AbortSignal) => {
    try {
      setRefreshing(true);
      const next = await requestOverview(signal);
      setOverview(next);
      setError(null);
    } catch (caught) {
      if ((caught as DOMException).name !== "AbortError") setError(caught instanceof Error ? caught.message : t("systemOverview.load-failed"));
    } finally {
      if (!signal?.aborted) setRefreshing(false);
    }
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    void refresh(controller.signal);
    const timer = window.setInterval(() => void refresh(controller.signal), 15_000);
    return () => { controller.abort(); window.clearInterval(timer); };
  }, [refresh]);

  const servers = overview?.servers ?? [];
  const recentJobs = overview?.jobs?.recent ?? [];
  // Считаем прямо по списку узлов, а не по server_counts: бэкенд отдаёт ключ failed,
  // но сумма «работают + требуют внимания» обязана сходиться с числом строк.
  const workingServers = useMemo(() => servers.filter((server) => server.status === "online").length, [servers]);
  const problems = useMemo(() => [...servers.filter((server) => server.status !== "online")].sort((a, b) => problemRank(a.status) - problemRank(b.status)), [servers]);
  const failedServers = useMemo(() => servers.filter((server) => server.status === "failed").length, [servers]);
  const failedJobs = useMemo(() => recentJobs.filter((job) => job.status === "failed" || job.status === "error").slice(0, 6), [recentJobs]);
  const activeJobs = useMemo(() => recentJobs.filter((job) => job.status === "running" || String(job.status || "").startsWith("queued")).slice(0, 4), [recentJobs]);
  const queuedCount = overview?.jobs?.queued?.length ?? 0;
  const backgroundCount = overview?.jobs?.background?.length ?? 0;
  const update = overview?.update;
  const updateRunning = updating || update?.current?.status === "running";
  const publicUrl = overview?.hub_public_url || overview?.public_origin;
  const shellVersions = Object.entries(overview?.shell_builds?.versions ?? {}).map(([version, count]) => `${version}×${number(count)}`).join(", ") || "—";

  const health = error ? "error" : problems.length > 0 || failedJobs.length > 0 ? "warning" : "healthy";
  const healthTitle = health === "error" ? t("systemOverview.health-unavailable") : health === "warning" ? t("systemOverview.health-warning") : t("systemOverview.health-good");
  const healthText = health === "error"
    ? t("systemOverview.health-error-detail")
    : health === "warning"
      ? [problems.length ? t("systemOverview.server-issues", { count: problems.length }) : "", failedJobs.length ? t("systemOverview.job-issues", { count: failedJobs.length }) : ""].filter(Boolean).join(" ")
      : t("systemOverview.health-good-detail");

  const triggerUpdate = async () => {
    setUpdating(true);
    setError(null);
    try {
      const response = await fetch("/admin/api/update", { method: "POST", credentials: "same-origin", headers: { Accept: "application/json", "Content-Type": "application/json" }, body: "{}" });
      if (!response.ok) throw new Error(t("systemOverview.update-http", { status: response.status }));
      await refresh();
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : t("systemOverview.update-failed"));
    } finally {
      setUpdating(false);
    }
  };

  return (
    <div className="page-shell">
      <PageHeader
       
        title={t("nav.overview")}
        description={t("systemOverview.description")}
        actions={<><StatusBadge state={error ? "error" : "ready"}>{refreshing ? t("raw.refreshing") : error ? t("systemOverview.offline") : t("systemOverview.current")}</StatusBadge><button className="button secondary" type="button" onClick={() => void refresh()} disabled={refreshing}>{t("operations.refresh")}</button></>}
      />

      <ErrorNotice message={error} />

      <section className={`health-hero health-${health}`} aria-live="polite">
        <div className="health-icon" aria-hidden="true">{health === "healthy" ? "✓" : health === "warning" ? "!" : "×"}</div>
        <div className="health-copy"><h2>{healthTitle}</h2><p>{healthText}</p></div>
        {health === "warning" && <div className="health-actions">{problems.length > 0 && <a className="button secondary" href="#agents">{t("systemOverview.check-servers")}</a>}{failedJobs.length > 0 && <a className="button secondary" href="#jobs">{t("systemOverview.view-errors")}</a>}</div>}
      </section>

      <section className="overview-summary-strip" aria-label={t("systemOverview.summary")}>
        <a href="#agents"><span>{t("serverDiagnostics.servers")}</span><strong>{t("systemOverview.working", { count: workingServers })}</strong><small>{problems.length > 0 ? t(failedServers > 0 ? "systemOverview.issues-failed" : "systemOverview.issues", { count: problems.length, failed: failedServers }) : t("systemOverview.no-problems")}</small></a>
        <a href="#jobs"><span>{t("nav.tasks")}</span><strong>{t("systemOverview.running", { count: backgroundCount })}</strong><small>{queuedCount > 0 ? t("systemOverview.queued", { count: queuedCount }) : t("systemOverview.queue-empty")}</small></a>
        <a href="#clients"><span>{t("systemOverview.access")}</span><strong>{t("systemOverview.client-count", { count: overview?.client_count ?? 0 })}</strong><small>{t("systemOverview.manage-access")}</small></a>
      </section>

      {(problems.length > 0 || failedJobs.length > 0) && <section className="attention-stack" aria-label={t("systemOverview.needs-attention")}>
        {problems.length > 0 && <article className="card overview-panel attention-panel">
          <div className="card-heading"><div><h2>{t("serverDiagnostics.servers")}</h2></div><span className="count-pill">{number(problems.length)}</span></div>
          <div className="compact-list">{problems.map((server) => {
            const qualifier = serverRowQualifier(server.server_id, server.name, server.kind, server.meta);
            const hasLastSeen = hasServerLastSeen(server.last_seen);
            return <a className="compact-row" href="#agents" key={server.server_id ?? server.name}><span className={`status-dot status-${server.status ?? "unknown"}`} /><span><strong>{friendlyServerName(server.server_id, server.name)}{qualifier ? <span className="small-pill"> · {qualifier}</span> : null}</strong><small>{serverStatusLabel(server.status)}{hasLastSeen ? <span title={formatTimestamp(server.last_seen)}> {" "}{t("systemOverview.last-response", { time: formatServerLastSeen(server.status, server.last_seen) })}</span> : " · " + t("format.never-responded")}</small></span></a>;
          })}</div>
        </article>}

        {failedJobs.length > 0 && <article className="card overview-panel attention-panel">
          <div className="card-heading"><div><h2>{t("systemOverview.recent-tasks")}</h2></div><a className="text-button" href="#jobs">{t("systemOverview.all-tasks")}</a></div>
          <div className="compact-list">{failedJobs.map((job) => <a className="compact-row" href="#jobs" key={job.job_id}><span className={`job-state job-${job.status ?? "unknown"}`}>{jobStatusLabel(job.status)}</span><span><strong>{friendlyActionName(job.tool_name)}</strong><small>{job.error_preview || job.command || job.arguments_preview || t("systemOverview.task-details")} · <span title={formatTimestamp(job.created_at)}>{formatTimestamp(job.created_at)}</span></small></span></a>)}</div>
        </article>}
      </section>}

      {activeJobs.length > 0 && <section className="card overview-panel current-work-panel">
        <div className="card-heading"><div><h2>{t("systemOverview.active-tasks")}</h2></div><a className="text-button" href="#jobs">{t("systemOverview.all-tasks")}</a></div>
        <div className="compact-list">{activeJobs.map((job) => <a className="compact-row" href="#jobs" key={job.job_id}><span className={`job-state job-${job.status ?? "unknown"}`}>{jobStatusLabel(job.status)}</span><span><strong>{friendlyActionName(job.tool_name)}</strong><small title={formatTimestamp(job.created_at)}>{formatTimestamp(job.created_at)}</small></span></a>)}</div>
      </section>}

      <details className="card overview-system-card overview-tech-details"><summary>{t("systemOverview.technical-info")}</summary>
        <div className="card-heading"><div><h2>{t("systemOverview.versions")}</h2></div><button className="button primary" type="button" onClick={() => void triggerUpdate()} disabled={updateRunning}>{updateRunning ? t("raw.refreshing") : t("systemOverview.update-node")}</button></div>
        <div className="system-facts">
          <div><span>{t("systemOverview.main-service")}</span><strong>{t("systemOverview.version", { version: String(overview?.build?.build_version ?? "—") })}</strong><small>{overview?.build?.git_commit?.slice(0, 7) || t("systemOverview.code-version-unknown")}</small></div>
          <div><span>{t("systemOverview.agents")}</span><strong>{shellVersions}</strong><small>{t("systemOverview.agent-versions")}</small></div>
          <div><span>{t("systemOverview.system-address")}</span><strong>{publicUrl ? <a href={publicUrl} target="_blank" rel="noreferrer">{publicUrl}</a> : "—"}</strong><small>{overview?.now_fmt || t("systemOverview.refresh-period")}</small></div>
        </div>
        {update?.last_result?.message && <div className={`inline-note ${update.last_result.status === "error" ? "danger-note" : ""}`}>{update.last_result.message}</div>}
      </details>
    </div>
  );
}

/** Ошибки показываем раньше молчаливых stale-узлов: у них статус уже не про возраст. */
function problemRank(status?: string): number {
  if (status === "failed") return 0;
  if (status === "offline") return 1;
  return 2;
}
