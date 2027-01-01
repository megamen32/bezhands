import { locale, number, t } from "./i18n";
import TaskList from "./TaskList";
import { useEffect, useRef, useState, type KeyboardEvent } from "react";
import { adminMcpAttachRequest, getMachinesOverview, getRuntimeOverview, getProfileToolCatalog, readServerResourceJob, sampleServerResources, type ProfileToolCatalog, type ResourceSampleResult } from "./api";
import AttachMcpPanel from "./AttachMcpPanel";
import V2Dialog from "./V2Dialog";
import { filterMachineMcps, machineRuntime, machineStatusLabel, machineToolCount, mergeMachineMcps, parseMachineMcpInventory, parseMachineOverview, parseRuntimeOverview, resourceGauges, runningMachineJobs, type MachineMcpInventory, type MachineOverview, type ResourceGauge } from "./machineData";
import { formatTimestamp } from "./ui/format";
import { groupPhysicalMachines } from "./physicalMachines";
import MachineSummary from "./MachineSummary";
import RecentCalls from "./RecentCalls";
import WaitingCommands from "./WaitingCommands";
import McpTools from "./McpTools";
import "./MachinesScreen.css";

type InventoryState = { machineId: string; loading: boolean; data: MachineMcpInventory | null; error: string | null };
type ResourceState = { busy: boolean; result: ResourceSampleResult | null; error: string | null };
type AddSource = "choose" | "url" | "stdio";

function delay(milliseconds: number, signal: AbortSignal): Promise<void> {
  return new Promise((resolve, reject) => {
    const abort = () => { window.clearTimeout(timer); reject(new DOMException("Aborted", "AbortError")); };
    const timer = window.setTimeout(() => { signal.removeEventListener("abort", abort); resolve(); }, milliseconds);
    signal.addEventListener("abort", abort, { once: true });
    if (signal.aborted) abort();
  });
}

function Gauge({ gauge }: { gauge: ResourceGauge }) {
  return <article className="v2-machine-gauge" aria-label={`${gauge.label}: ${gauge.value}`}>
    <svg width="64" height="64" viewBox="0 0 36 36" aria-hidden="true">
      <circle cx="18" cy="18" r="15.9" fill="none" stroke="#E8E8ED" strokeWidth="3.6" />
      {gauge.percent !== null && <circle cx="18" cy="18" r="15.9" fill="none" stroke={gauge.percent > 75 ? "#FF9F0A" : "#0071E3"} strokeWidth="3.6" strokeDasharray={`${gauge.percent} 100`} strokeLinecap="round" transform="rotate(-90 18 18)" />}
    </svg>
    <div><span className="v2-machine-gauge-label">{gauge.label}</span><strong className={gauge.percent === null ? "is-unavailable" : ""}>{gauge.value}</strong>{gauge.detail && <small>{gauge.detail}</small>}</div>
  </article>;
}

export default function MachinesScreen() {
  const [overview, setOverview] = useState<MachineOverview | null>(null);
  const [runtime, setRuntime] = useState<ReturnType<typeof parseRuntimeOverview> | null>(null);
  const [runtimeError, setRuntimeError] = useState(false);
  const [overviewLoading, setOverviewLoading] = useState(true);
  const [overviewError, setOverviewError] = useState<string | null>(null);
  const [selected, setSelected] = useState(() => new URLSearchParams(window.location.hash.split("?")[1] ?? "").get("machine_id") ?? "");
  const [revision, setRevision] = useState(0);
  const [inventoryRevision, setInventoryRevision] = useState(0);
  const [inventory, setInventory] = useState<InventoryState | null>(null);
  const [catalog, setCatalog] = useState<ProfileToolCatalog | null>(null);
  const [query, setQuery] = useState("");
  const [resources, setResources] = useState<Record<string, ResourceState>>({});
  const resourceRequests = useRef(new Map<string, AbortController>());
  const tabRefs = useRef(new Map<string, HTMLButtonElement>());
  const [add, setAdd] = useState<{ target: string; source: AddSource } | null>(null);
  const [attachBusy, setAttachBusy] = useState(false);
  const canonical = overview?.canonical === true;
  const selectedMachine = overview?.machines.find((item) => item.id === selected);

  useEffect(() => {
    const syncRoute = () => {
      const id = new URLSearchParams(window.location.hash.split("?")[1] ?? "").get("machine_id") ?? "";
      setSelected(id && (!overview || overview.machines.some(machine => machine.id === id)) ? id : overview?.machines[0]?.id ?? "");
      setQuery("");
    };
    window.addEventListener("hashchange", syncRoute);
    window.addEventListener("popstate", syncRoute);
    return () => { window.removeEventListener("hashchange", syncRoute); window.removeEventListener("popstate", syncRoute); };
  }, [overview]);

  useEffect(() => {
    const controller = new AbortController();
    setOverviewLoading(true);
    setOverviewError(null);
    setRuntime(null);
    setRuntimeError(false);
    void getMachinesOverview(controller.signal).then((body) => {
      const next = parseMachineOverview(body);
      if (controller.signal.aborted) return;
      setOverview(next);
      if (next.canonical) {
        void getRuntimeOverview(controller.signal).then((data) => {
          if (!controller.signal.aborted) setRuntime(parseRuntimeOverview(data));
        }).catch(() => { if (!controller.signal.aborted) setRuntimeError(true); });
      } else setRuntime(parseRuntimeOverview(body));
      setSelected((current) => next.machines.some((machine) => machine.id === current) ? current : next.machines[0]?.id ?? "");
    }).catch(() => {
      if (!controller.signal.aborted) setOverviewError(t("machines.could-not-refresh-machines-and"));
    }).finally(() => { if (!controller.signal.aborted) setOverviewLoading(false); });
    // The catalog is only a cached read; it never probes every MCP on a host.
    void getProfileToolCatalog().then((next) => { if (!controller.signal.aborted) setCatalog(next); }).catch(() => { if (!controller.signal.aborted) setCatalog(null); });
    return () => controller.abort();
  }, [revision]);

  useEffect(() => {
    if (!selected || canonical) return;
    const controller = new AbortController();
    setInventory({ machineId: selected, loading: true, data: null, error: null });
    void adminMcpAttachRequest<unknown>({ target: selected, action: "list" }, controller.signal).then((body) => {
      const data = parseMachineMcpInventory(body, selected);
      if (!controller.signal.aborted) setInventory({ machineId: selected, loading: false, data, error: null });
    }).catch(() => {
      if (!controller.signal.aborted) setInventory({ machineId: selected, loading: false, data: null, error: t("machines.the-current-mcp-list-is") });
    });
    return () => controller.abort();
  }, [selected, revision, inventoryRevision, canonical]);

  useEffect(() => {
    const requests = resourceRequests.current;
    return () => { for (const controller of requests.values()) controller.abort(); requests.clear(); };
  }, []);

  const sampleResources = async () => {
    if (!selected || selectedMachine?.primaryAvailable === false || resourceRequests.current.has(selected)) return;
    const key = selected;
    const target = selectedMachine?.primaryTarget ?? selected;
    const controller = new AbortController();
    resourceRequests.current.set(key, controller);
    const previous = resources[key]?.result ?? null;
    setResources((current) => ({ ...current, [key]: { busy: true, result: previous, error: null } }));
    try {
      let result = previous?.status === "pending" ? previous : await sampleServerResources(target, controller.signal);
      if (!controller.signal.aborted) setResources((current) => ({ ...current, [key]: { busy: true, result, error: null } }));
      for (let attempt = 0; result.status === "pending" && attempt < 8; attempt += 1) {
        await delay(400, controller.signal);
        result = await readServerResourceJob(result.job_id, target, controller.signal);
      }
      if (!controller.signal.aborted) setResources((current) => ({ ...current, [key]: { busy: false, result, error: null } }));
    } catch {
      if (!controller.signal.aborted) setResources((current) => ({ ...current, [key]: { busy: false, result: current[key]?.result ?? previous, error: t("machines.resource-data-unavailable-could-not") } }));
    } finally { resourceRequests.current.delete(key); }
  };

  const machines = overview?.machines ?? [];
  const versions = selectedMachine && machineRuntime(selectedMachine, runtime, overviewLoading || !!overviewError);
  const machine = selectedMachine;
  const scopedInventory: InventoryState | null = canonical ? { machineId: selected, loading: false, error: null, data: { servers: (overview?.registered ?? []).filter((row) => row.machineId === selected), complete: machine?.catalogComplete === true } } : inventory?.machineId === selected ? inventory : null;
  const mcps = mergeMachineMcps(selected, machines, overview?.registered ?? [], scopedInventory?.data ?? null);
  const shownMcps = filterMachineMcps(mcps, query, catalog);
  const resource = resources[selected];
  const summary = resource?.result && resource.result.status !== "pending" ? resource.result : null;
  const running = runningMachineJobs(overviewError ? null : overview?.jobs ?? null, selected, machines, [...mcps, ...(overview?.registered ?? [])]);
  const selectTab = (next: string) => { setSelected(next); setQuery(""); window.history.replaceState(null, "", "#agents?machine_id=" + encodeURIComponent(next)); };
  const groups = groupPhysicalMachines(machines);
  const selectedGroup = groups.find((group) => group.instances.some((instance) => instance.id === selected));
  const selectGroup = (group: (typeof groups)[number]) => {
    if (group.id !== selectedGroup?.id) selectTab(group.instances[0].id);
  };
  const tabKey = (event: KeyboardEvent<HTMLButtonElement>, index: number) => {
    const next = event.key === "ArrowRight" ? (index + 1) % groups.length : event.key === "ArrowLeft" ? (index - 1 + groups.length) % groups.length : event.key === "Home" ? 0 : event.key === "End" ? groups.length - 1 : -1;
    if (next < 0) return;
    event.preventDefault();
    selectGroup(groups[next]);
    tabRefs.current.get(groups[next].id)?.focus();
  };
  // A new MCP reaches this page with the next signal of the client, so look again a few times.
  const [recheck, setRecheck] = useState(0);
  useEffect(() => {
    if (!recheck) return;
    const timer = window.setTimeout(() => { setRecheck(recheck - 1); setRevision((value) => value + 1); }, 4000);
    return () => window.clearTimeout(timer);
  }, [recheck]);
  const closeAdd = () => { if (!attachBusy) { setAdd(null); if (canonical) { setRevision((value) => value + 1); setRecheck(10); } else setInventoryRevision((value) => value + 1); } };

  return <div className="v2-page v2-machines-page">
    <header className="v2-page-header"><h1>{t("machines.machines-and-mcp")}</h1><button type="button" className="v2-button" disabled={overviewLoading} onClick={() => setRevision((value) => value + 1)}>{overviewLoading ? t("machines.refreshing") : t("machines.refresh")}</button></header>
    {overviewError && <div className="v2-error" role="alert">{overviewError}</div>}
    {runtimeError && <p className="v2-notice">{t("machines.the-hub-did-not-provide")}</p>}
    {overviewLoading && !overview && <div className="v2-loading" role="status">{t("machines.loading-machines")}</div>}
    {!overviewLoading && machines.length === 0 && <div className="v2-card v2-empty">{overview ? t("machines.no-machines-connected-yet") : t("machines.no-data")}</div>}
    {machines.length > 0 && <>
      <div className="v2-machine-tabs" role="tablist" aria-label={t("machines.machine")}>{groups.map((group, index) => <button key={group.id} id={`machine-tab-${encodeURIComponent(group.id)}`} ref={(element) => { if (element) tabRefs.current.set(group.id, element); else tabRefs.current.delete(group.id); }} type="button" role="tab" aria-selected={selectedGroup?.id === group.id} aria-controls="machine-panel" tabIndex={selectedGroup?.id === group.id ? 0 : -1} onClick={() => selectGroup(group)} onKeyDown={(event) => tabKey(event, index)} title={machineStatusLabel(group.status)}><span className={`v2-machine-dot is-${group.status === "online" ? "online" : "offline"}`} aria-hidden="true" />{group.name}<span className="v2-visually-hidden"> · {machineStatusLabel(group.status)}</span></button>)}</div>
      {machine && selectedGroup && <div id="machine-panel" role="tabpanel" aria-labelledby={`machine-tab-${encodeURIComponent(selectedGroup.id)}`}>
        <MachineSummary key={selectedGroup.id} machine={machine} group={selectedGroup} machines={machines} revision={overview?.displayRevision} versions={versions || { hub: "", shell: "" }} onSelect={selectTab} onSaved={() => setRevision((value) => value + 1)} />
        <div className="v2-machine-resource-heading"><h2>{t("machines.resource-usage")}</h2><span className="v2-muted">{summary?.sampled_at ? t("machines.measured", { v0: formatTimestamp(summary.sampled_at) }) : ""}</span><button type="button" className="v2-text-button" disabled={resource?.busy || machine.status !== "online" || machine.primaryAvailable === false} onClick={() => void sampleResources()}>{resource?.busy ? t("machines.measuring") : resource?.result?.status === "pending" ? t("machines.check-measurement") : summary ? t("machines.measure-again") : t("machines.measure")}</button></div>
        {summary ? <section className="v2-machine-gauges" aria-label={t("machines.machine-resources")}>{resourceGauges(summary).map((gauge) => <Gauge key={gauge.label} gauge={gauge} />)}</section>
          : !resource?.busy && !resource?.result && !resource?.error && <p className="v2-muted">{machine.status === "online" ? t("machines.measure-cpu-memory-and-disk") : t("machines.measurements-are-available-when-the")}</p>}
        {resource?.result?.status === "pending" && !resource.busy && <p className="v2-muted" role="status">{t("machines.the-measurement-is-still-running")}</p>}
        {resource?.error && <p className="v2-notice" role="status">{resource.error}</p>}
        <section className="v2-machine-running" aria-labelledby="machine-running-title">
          <div className="v2-machine-section-heading"><h2 id="machine-running-title">{t("machines.running-now")}</h2><a href={`#jobs?${canonical ? "machine_id" : "server_id"}=${encodeURIComponent(selected)}`} className="v2-text-button">{t("machines.all-tasks")}</a></div>
          {canonical ? <TaskList key={selected + ":" + revision} compact initialFilters={{ machine_id: selected, bucket: "active" }} /> : (running && running.length > 0 ? <>{running.map((job) => <article key={job.id} className="v2-machine-job"><span className="v2-machine-job-mark" aria-hidden="true">⌘</span><div className="v2-machine-job-copy"><strong>{job.tool}</strong><span>{t("machines.client-no-data-duration-no")}</span>{job.createdAt !== undefined && <span>{t("machines.created") + " "}{formatTimestamp(job.createdAt)}</span>}</div><a className="v2-text-button" href={`#jobs?server_id=${encodeURIComponent(selected)}&job_id=${encodeURIComponent(job.id)}`} aria-label={t("machines.open-task", { v0: job.tool })}>{t("machines.open")}</a></article>)}<p className="v2-machine-running-note">{t("machines.cancellation-no-data")}</p></> : <div className="v2-machine-no-jobs">{t("machines.no-data")}{running !== null && <span>{t("machines.there-are-no-running-tasks")}</span>}</div>)}
        </section>
        {canonical && machine.primaryTarget && <WaitingCommands key={machine.primaryTarget + ":" + revision} target={machine.primaryTarget} machine={machine.name} />}
        {canonical && <RecentCalls key={selected} filter={{ machine: (machine.primaryTarget ?? selected).replace(/^shell:/, "") }} all={t("machines.all-commands-on-this-machine")} />}
        <section className="v2-machine-mcps" aria-labelledby="machine-mcps-title">
          <div className="v2-machine-section-heading"><h2 id="machine-mcps-title">{t("machines.mcp-on-this-machine")}{mcps.length > 0 || scopedInventory?.data?.complete ? ` · ${number(mcps.length)}` : ""}</h2><label className="v2-search"><span className="v2-visually-hidden">{t("machines.search-mcp-services-and-tools")}</span><input type="search" value={query} onChange={(event) => setQuery(event.target.value)} placeholder={t("machines.search-mcp")} /></label></div>
          {canonical && machine.counts && <p className="v2-muted">{([["ready", t("machines.ready")], ["failed", t("machines.failed")], ["auth_required", t("machines.need-sign-in")]] as const).filter(([key]) => machine.counts![key]).map(([key, label]) => `${label}: ${number(machine.counts![key] ?? 0)}`).join(" · ")}</p>}
          {scopedInventory?.loading && <p className="v2-muted" role="status">{t("machines.refreshing-mcp-list")}</p>}
          {scopedInventory?.error && <p className="v2-notice" role="status">{scopedInventory.error}</p>}
          {scopedInventory?.data && !scopedInventory.data.complete && <p className="v2-muted">{t("machines.the-client-has-not-sent")}</p>}
          {!scopedInventory?.loading && shownMcps.length === 0 && <p className="v2-muted">{query.trim() ? t("machines.no-matches") : scopedInventory?.data?.complete ? t("machines.no-mcp-services-yet-an") : t("machines.no-mcp-services-are-visible")}</p>}
          <div className="v2-machine-mcp-grid">{shownMcps.map((mcp) => {
            const tools = machineToolCount(mcp, catalog);
            return <article key={mcp.target} className={`v2-machine-mcp-card${mcp.status === "awaiting_approval" ? " is-pending" : ""}`} aria-label={`${mcp.name} · ${machineStatusLabel(mcp.status)}`}>
              <div className="v2-machine-mcp-title"><span className="v2-machine-mcp-icon" aria-hidden="true">{mcp.name.charAt(0).toLocaleUpperCase(locale())}</span><strong title={mcp.name}>{mcp.name}</strong><span className={`v2-machine-dot is-${mcp.status === "online" ? "online" : mcp.status === "awaiting_approval" ? "pending" : "offline"}`} aria-hidden="true" /></div>
              <span className="v2-machine-mcp-state">{mcp.status !== "unknown" ? machineStatusLabel(mcp.status) : mcp.transport === "stdio" ? t("machines.starts-on-demand") : t("machines.not-checked-yet")}{mcp.transport ? ` · ${mcp.transport}` : ""}</span>
              {mcp.status !== "awaiting_approval" && mcp.status !== "disabled" && <McpTools target={mcp.parentId || machine.primaryTarget || selected} mcp={mcp.ref} count={mcp.toolsCount ?? tools?.count} />}
              {mcp.status === "awaiting_approval" && <><a className="v2-text-button" href="#security">{t("machines.approval-requests")}</a></>}
            </article>;
          })}<button type="button" className="v2-machine-add" disabled={machine.primaryAvailable === false} onClick={() => { setAttachBusy(false); setAdd({ target: machine.primaryTarget ?? selected, source: "choose" }); }}><span aria-hidden="true">＋</span>{" " + t("machines.add-mcp")}</button></div>
        </section>
      </div>}
    </>}
    {add && <V2Dialog title={t("machines.add-mcp")} onClose={closeAdd} busy={attachBusy}><div className="v2-machine-attach">
      {add.source === "choose" && <p className="v2-muted">{t("machines.mcp-gives-agents-more-tools") + " "}<a href="#clients?new=1">{t("machines.connections")}</a>.</p>}
      {add.source === "choose" ? <div className="v2-machine-add-sources"><button type="button" onClick={() => setAdd({ ...add, source: "url" })}><span aria-hidden="true">↗</span><strong>{t("machines.by-url")}</strong><small>{t("machines.an-online-service-with-an")}</small></button><button type="button" onClick={() => setAdd({ ...add, source: "stdio" })}><span aria-hidden="true">⌘</span><strong>{t("machines.program-on-a-machine")}</strong><small>{t("machines.a-command-the-client-runs")}</small></button></div> : <AttachMcpPanel current={add.target} initialSource={add.source} onBusyChange={setAttachBusy} />}
    </div></V2Dialog>}
  </div>;
}
