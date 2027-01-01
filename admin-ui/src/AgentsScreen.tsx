import { locale, number, t } from "./i18n";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { getLatestJobForServer, readServerResourceJob, sampleServerResources, type ResourceComponent, type ResourceSampleResult } from "./api";
import { ErrorNotice, PageHeader, StatusBadge } from "./ui/Primitives";
import { formatServerLastSeen, formatTimestamp, friendlyServerName, hasServerLastSeen, serverRowQualifier, serverStatusLabel } from "./ui/format";
import AttachMcpPanel from "./AttachMcpPanel";
import { reportedBuildLabel } from "./machineData";

type Server = {
  server_id?: string;
  name?: string;
  status?: string;
  kind?: string;
  transport?: string;
  last_seen?: string | number;
  capabilities?: string[];
  meta?: Record<string, unknown>;
};

type Overview = { servers?: Server[]; build?: { build_version?: unknown } };

type ConnectInfo = {
  hub_url?: string;
  mcp_endpoint?: string;
  shell_token?: string;
  transport?: string;
  install_command?: string;
  env_block?: string;
};

function CopyButton({ value, label }: { value: string; label: string }) {
  const [copied, setCopied] = useState(false);
  return <button className="button secondary" type="button" onClick={async () => {
    try {
      await navigator.clipboard.writeText(value);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1500);
    } catch { setCopied(false); }
  }}>{copied ? t("secretReveal.copied") : label}</button>;
}

function ConnectAgentPanel() {
  const [info, setInfo] = useState<ConnectInfo | null>(null);
  const [open, setOpen] = useState(false);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const reveal = async () => {
    if (open) { setOpen(false); return; }
    try {
      setLoading(true);
      const response = await fetch("/admin/api/agents/connect-info", { credentials: "same-origin", headers: { Accept: "application/json" } });
      const data = await response.json() as ConnectInfo & { detail?: string };
      if (!response.ok) throw new Error(data.detail || t("api.http-status", { status: response.status }));
      setInfo(data);
      setError(null);
      setOpen(true);
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : t("serverDiagnostics.connect-code-failed"));
    } finally { setLoading(false); }
  };

  return <section className="card connect-agent-panel">
    <div className="card-heading"><div><h2>{t("serverDiagnostics.connect-shell")}</h2></div><button className="text-button" type="button" disabled={loading} onClick={() => void reveal()}>{loading ? t("serverDiagnostics.fetching") : open ? t("secretReveal.hide") : t("serverDiagnostics.show-code")}</button></div>
    {open && info && <>
      <p className="muted-help">{t("serverDiagnostics.attach-instructions", { url: info.hub_url ?? "—" })}</p>
      <div className="connect-actions"><pre className="connect-code">{info.install_command}</pre><CopyButton value={info.install_command ?? ""} label={t("serverDiagnostics.copy-install")} /></div>
      <div className="connect-actions"><pre className="connect-code">{info.env_block}</pre><CopyButton value={info.env_block ?? ""} label={t("serverDiagnostics.copy-env")} /></div>
      <p className="muted-help">{t("serverDiagnostics.token-warning")}</p>
    </>}
    {error && <ErrorNotice message={error} />}
  </section>;
}


function textValue(value: unknown): string {
  if (value === null || value === undefined) return "—";
  if (typeof value === "string" || typeof value === "number" || typeof value === "boolean") return String(value);
  try { return JSON.stringify(value); } catch { return String(value); }
}

function waitForResourceJob(jobId: string, serverId: string, signal: AbortSignal): Promise<ResourceSampleResult> {
  return new Promise((resolve, reject) => {
    let attempts = 0;
    const poll = async () => {
      if (signal.aborted) {
        reject(new DOMException("Aborted", "AbortError"));
        return;
      }
      if (attempts >= 8) {
        resolve({ server_id: serverId, status: "pending", job_id: jobId });
        return;
      }
      attempts += 1;
      try {
        await new Promise<void>((done, fail) => {
          const timer = window.setTimeout(done, 400);
          signal.addEventListener("abort", () => { window.clearTimeout(timer); fail(new DOMException("Aborted", "AbortError")); }, { once: true });
        });
        const next = await readServerResourceJob(jobId, serverId, signal);
        if (next.status === "pending") void poll();
        else resolve(next);
      } catch (error) { reject(error); }
    };
    void poll();
  });
}

function componentSummary(component: ResourceComponent): string {
  if (component.status === "unavailable") return component.error ? t("serverDiagnostics.unavailable-detail", { detail: component.error }) : t("serverDiagnostics.unavailable");
  return component.status === "partial" ? t("serverDiagnostics.partial") : t("serverDiagnostics.measured");
}

function formatResourceBytes(value: number | undefined): string {
  if (value === undefined) return t("serverDiagnostics.no-data");
  return t("serverDiagnostics.gib", { value: number(value / (1024 ** 3), { maximumFractionDigits: 1 }) });
}

function resourceStateLabel(state: ResourceSampleResult["status"]): string {
  if (state === "available") return t("serverDiagnostics.sampled");
  if (state === "partial") return t("serverDiagnostics.sampled-partial");
  if (state === "pending") return t("serverDiagnostics.sampling");
  return t("serverDiagnostics.metrics-unavailable");
}

function resourceComponentValue(component: ResourceComponent, value: string): string {
  return component.status === "unavailable" ? componentSummary(component) : value;
}

export default function AgentsScreen() {
  const [attachOpen, setAttachOpen] = useState(false);
  const [servers, setServers] = useState<Server[]>([]);
  const [hubBuild, setHubBuild] = useState<unknown>();
  const [filter, setFilter] = useState("");
  const [status, setStatus] = useState("all");
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [resources, setResources] = useState<ResourceSampleResult | null>(null);
  const [resourcesLoading, setResourcesLoading] = useState(false);
  const [resourcesError, setResourcesError] = useState<string | null>(null);
  const [latestJob, setLatestJob] = useState<Awaited<ReturnType<typeof getLatestJobForServer>>>(null);
  const [latestJobLoading, setLatestJobLoading] = useState(false);
  const [latestJobError, setLatestJobError] = useState<string | null>(null);
  const resourceRequest = useRef<AbortController | null>(null);

  const load = useCallback(async (signal?: AbortSignal) => {
    try {
      setLoading(true);
      const response = await fetch("/admin/api/overview?limit=20", { credentials: "same-origin", signal, headers: { Accept: "application/json" } });
      if (!response.ok) throw new Error(t("api.http-status", { status: response.status }));
      const data = await response.json() as Overview;
      setServers(Array.isArray(data.servers) ? data.servers : []);
      setHubBuild(data.build?.build_version);
      setError(null);
    } catch (caught) {
      if ((caught as DOMException).name !== "AbortError") setError(caught instanceof Error ? caught.message : t("resources.servers-failed"));
    } finally { if (!signal?.aborted) setLoading(false); }
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    void load(controller.signal);
    const timer = window.setInterval(() => void load(controller.signal), 15_000);
    return () => { controller.abort(); window.clearInterval(timer); };
  }, [load]);

  const language = locale();
  const filtered = useMemo(() => servers.filter((server) => {
    if (status === "offline" && server.status !== "offline" && server.status !== "stale") return false;
    if (status !== "all" && status !== "offline" && server.status !== status) return false;
    if (!filter.trim()) return true;
    const displayName = friendlyServerName(server.server_id, server.name);
    const qualifier = serverRowQualifier(server.server_id, server.name, server.kind, server.meta);
    return `${displayName} ${qualifier} ${JSON.stringify(server)}`.toLocaleLowerCase(language).includes(filter.trim().toLocaleLowerCase(language));
  }), [servers, filter, status, language]);
  const selected = servers.find((server) => server.server_id === selectedId) ?? null;
  const selectedShellId = selected?.server_id?.startsWith("shell:") ? selected.server_id : null;

  const loadResources = useCallback(async (serverId: string, resumeJobId?: string) => {
    resourceRequest.current?.abort();
    const controller = new AbortController();
    resourceRequest.current = controller;
    setResources(null);
    setResourcesError(null);
    setResourcesLoading(true);
    try {
      let result: ResourceSampleResult;
      if (resumeJobId) {
        result = await waitForResourceJob(resumeJobId, serverId, controller.signal);
      } else {
        result = await sampleServerResources(serverId, controller.signal);
        if (result.status === "pending") result = await waitForResourceJob(result.job_id, serverId, controller.signal);
      }
      if (!controller.signal.aborted) setResources(result);
    } catch (caught) {
      if (!controller.signal.aborted && (caught as DOMException).name !== "AbortError") {
        setResourcesError(caught instanceof Error ? caught.message : t("serverDiagnostics.metrics-failed"));
      }
    } finally {
      if (!controller.signal.aborted) setResourcesLoading(false);
    }
  }, []);

  useEffect(() => {
    if (!selectedShellId) {
      resourceRequest.current?.abort();
      setResources(null);
      setResourcesError(null);
      setResourcesLoading(false);
      return;
    }
    void loadResources(selectedShellId);
    return () => resourceRequest.current?.abort();
  }, [selectedShellId, loadResources]);

  useEffect(() => {
    if (!selectedShellId || (selected?.status !== "offline" && selected?.status !== "stale")) {
      setLatestJob(null);
      setLatestJobError(null);
      return;
    }
    const controller = new AbortController();
    setLatestJob(null);
    setLatestJobError(null);
    setLatestJobLoading(true);
    void getLatestJobForServer(selectedShellId, controller.signal).then((job) => {
      if (!controller.signal.aborted) setLatestJob(job);
    }).catch((caught) => {
      if (!controller.signal.aborted) setLatestJobError(caught instanceof Error ? caught.message : t("serverDiagnostics.job-failed"));
    }).finally(() => { if (!controller.signal.aborted) setLatestJobLoading(false); });
    return () => controller.abort();
  }, [selectedShellId, selected?.status]);

  return <div className="page-shell">
    <PageHeader title={t("serverDiagnostics.servers")} description={t("serverDiagnostics.description")} actions={<><StatusBadge state={error ? "error" : "ready"}>{loading ? t("raw.refreshing") : t("serverDiagnostics.node-count", { count: filtered.length })}</StatusBadge><button className="button secondary" type="button" onClick={() => void load()} disabled={loading}>{t("operations.refresh")}</button><button className="button" type="button" aria-expanded={attachOpen} aria-controls="attach-mcp" onClick={() => setAttachOpen(!attachOpen)}>{t("serverDiagnostics.attach-mcp")}</button></>} />
    <ErrorNotice message={error} />
    {attachOpen && <AttachMcpPanel current={selectedShellId} />}
    <ConnectAgentPanel />
    <section className={`agent-native-layout ${selected ? "has-detail" : ""}`}>
      <article className="card agent-native-list">
        <p className="muted-help">{reportedBuildLabel(t("format.hub"), hubBuild, !error)}</p>
        <div className="list-toolbar"><input className="search" value={filter} onChange={(event) => setFilter(event.target.value)} placeholder={t("serverDiagnostics.filter-servers")} /><select value={status} onChange={(event) => setStatus(event.target.value)}><option value="all">{t("serverDiagnostics.all-statuses")}</option><option value="online">{t("serverDiagnostics.online")}</option><option value="offline">{t("serverDiagnostics.offline")}</option><option value="stale">{t("serverDiagnostics.stale")}</option><option value="failed">{t("format.error")}</option></select></div>
        {filtered.length === 0 && !loading ? <div className="compact-empty"><strong>{t("serverDiagnostics.no-servers")}</strong><span>{t("serverDiagnostics.filter-hint")}</span></div> : <div className="compact-list">{filtered.map((server) => {
          const qualifier = serverRowQualifier(server.server_id, server.name, server.kind, server.meta);
          const hasLastSeen = hasServerLastSeen(server.last_seen);
          const lastSeen = formatServerLastSeen(server.status, server.last_seen);
          const isShell = server.kind === "virtual_shell" || Boolean(server.server_id?.startsWith("shell:"));
          const shellBuild = isShell
            ? reportedBuildLabel(t("serverDiagnostics.client"), server.meta?.build_version, !error && server.status === "online" && hasLastSeen)
            : undefined;
          return <button type="button" className={`node-native-row ${selectedId === server.server_id ? "selected" : ""}`} key={server.server_id || server.name} onClick={() => setSelectedId(server.server_id || null)}><span className={`status-dot status-${server.status || "unknown"}`} /><span className="node-native-main"><strong>{friendlyServerName(server.server_id, server.name)}{qualifier ? <span className="small-pill"> · {qualifier}</span> : null}</strong><small>{hasLastSeen ? <span title={formatTimestamp(server.last_seen)}>{t("serverDiagnostics.last-response-time", { time: lastSeen })}</span> : t("format.never-responded")}</small>{shellBuild ? <small>{shellBuild}</small> : null}</span><span className="node-native-status">{serverStatusLabel(server.status)}</span></button>;
        })}</div>}
      </article>
      {selected && <aside className="card agent-detail-pane">
        <div className="card-heading"><div><h2>{friendlyServerName(selected.server_id, selected.name)}</h2></div><button className="text-button" type="button" onClick={() => setSelectedId(null)}>{t("nav.close")}</button></div>
        <dl className="detail-facts"><div><dt>{t("serverDiagnostics.technical-id")}</dt><dd>{selected.server_id || "—"}</dd></div><div><dt>{t("serverDiagnostics.state")}</dt><dd>{serverStatusLabel(selected.status)}</dd></div><div><dt>{t("serverDiagnostics.node-type")}</dt><dd>{serverRowQualifier(selected.server_id, selected.name, selected.kind, selected.meta) || selected.kind || "—"}</dd></div><div><dt>{t("serverDiagnostics.connection-type")}</dt><dd>{selected.kind || "—"}</dd></div><div><dt>{t("serverDiagnostics.last-response")}</dt><dd title={hasServerLastSeen(selected.last_seen) ? formatTimestamp(selected.last_seen) : undefined}>{formatServerLastSeen(selected.status, selected.last_seen)}</dd></div></dl>
        {selectedShellId && <section className="detail-section" aria-label={t("serverDiagnostics.metrics")}><div className="card-heading"><div><h3>{t("serverDiagnostics.node-resources")}</h3><p className="muted-help">{t("serverDiagnostics.snapshot", { node: selectedShellId })}</p></div><button className="button secondary" type="button" disabled={resourcesLoading} onClick={() => void loadResources(selectedShellId, resources?.status === "pending" ? resources.job_id : undefined)}>{resourcesLoading ? t("serverDiagnostics.fetching") : resources?.status === "pending" ? t("serverDiagnostics.check-result") : t("serverDiagnostics.refresh-metrics")}</button></div>
          {resourcesLoading && <p role="status">{t("serverDiagnostics.loading-metrics")}</p>}
          {resourcesError && <p className="warning-text" role="alert">{resourcesError}</p>}
          {resources && resources.status !== "pending" && <><p className="muted-help" role="status">{resourceStateLabel(resources.status)} {t("serverDiagnostics.measured-at", { time: resources.sampled_at ? formatTimestamp(resources.sampled_at) : t("serverDiagnostics.no-snapshot") })}{resources.node_status ? " " + t("serverDiagnostics.node-state", { status: serverStatusLabel(resources.node_status) }) : ""}{resources.error ? ` · ${resources.error}` : ""}</p><dl className="detail-facts resource-facts"><div><dt>CPU</dt><dd>{resourceComponentValue(resources.cpu, resources.cpu.utilization_percent === undefined ? componentSummary(resources.cpu) : t("serverDiagnostics.cpu", { percent: resources.cpu.utilization_percent, cores: resources.cpu.cores ?? "?" }))}{resources.cpu.status !== "unavailable" && resources.cpu.sample_interval_ms !== undefined ? " " + t("serverDiagnostics.interval", { time: t("units.ms", { value: resources.cpu.sample_interval_ms }) }) : ""}</dd></div><div><dt>{t("serverDiagnostics.memory")}</dt><dd>{resourceComponentValue(resources.memory, resources.memory.used_bytes === undefined ? componentSummary(resources.memory) : t("serverDiagnostics.memory-usage", { used: formatResourceBytes(resources.memory.used_bytes), total: formatResourceBytes(resources.memory.total_bytes), free: formatResourceBytes(resources.memory.available_bytes) }))}</dd></div><div><dt>{t("serverDiagnostics.root-disk")}</dt><dd>{resourceComponentValue(resources.root_filesystem, resources.root_filesystem.used_bytes === undefined ? componentSummary(resources.root_filesystem) : t("serverDiagnostics.disk-usage", { path: resources.root_filesystem.mount || "/", used: formatResourceBytes(resources.root_filesystem.used_bytes), total: formatResourceBytes(resources.root_filesystem.total_bytes), free: formatResourceBytes(resources.root_filesystem.free_bytes) }))}</dd></div></dl></>}
          {resources?.status === "pending" && <p role="status">{t("serverDiagnostics.sample-pending")}</p>}
        </section>}
        {selectedShellId && (selected.status === "offline" || selected.status === "stale") && <section className="detail-section" aria-label={t("serverDiagnostics.last-job")}><h3>{t("serverDiagnostics.last-job")}</h3>{latestJobLoading && <p role="status">{t("serverDiagnostics.searching-jobs")}</p>}{latestJobError && <p className="warning-text" role="alert">{latestJobError}</p>}{!latestJobLoading && !latestJobError && !latestJob && <p className="muted-help">{t("serverDiagnostics.no-jobs")}</p>}{latestJob && <p><a className="button secondary" href={`#jobs?server_id=${encodeURIComponent(latestJob.server_id)}&job_id=${encodeURIComponent(latestJob.job_id)}`}>{t("serverDiagnostics.open-last-task", { task: latestJob.tool_name || latestJob.job_id })}</a><small className="muted-help">{t("serverDiagnostics.offline-history")}</small></p>}</section>}
        <details className="detail-section technical-details"><summary>{t("serverDiagnostics.capabilities")}</summary><div className="pill-wrap">{selected.capabilities?.length ? selected.capabilities.map((cap) => <span className="small-pill" key={cap}>{cap}</span>) : <span className="muted-help">{t("serverDiagnostics.no-capabilities")}</span>}</div></details>
        <details className="detail-section technical-details"><summary>{t("serverDiagnostics.metadata")}</summary>{Object.keys(selected.meta ?? {}).length ? <dl className="meta-grid">{Object.entries(selected.meta ?? {}).map(([key, value]) => <div key={key}><dt>{key}</dt><dd>{textValue(value)}</dd></div>)}</dl> : <p className="muted-help">{t("serverDiagnostics.no-metadata")}</p>}</details>
      </aside>}
    </section>
  </div>;
}
