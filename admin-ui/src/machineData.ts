import { locale, t } from "./i18n";
import type { ProfileToolCatalog, ServerResourceSummary } from "./api";
import { friendlyServerName } from "./ui/format";

export type MachineCounts = Record<"configured" | "enabled" | "registered" | "ready" | "failed" | "auth_required", number | null>;
export type Machine = { id: string; name: string; hostname?: string; physicalId?: string; physicalSource?: string; reportedName?: string; displayAlias?: string; computerHint?: string; nodeCount?: number; status: string; primaryTarget?: string; primaryAvailable?: boolean; identityVerified?: boolean; targets?: string[]; aliases?: string[]; counts?: MachineCounts; countsComplete?: Record<string, boolean>; catalogComplete?: boolean; catalogFresh?: boolean; lastSeen?: number; statusSource?: string;
  lifecycle?: string; statusReason?: string; hubBuild?: number; shellBuild?: number; targetBuild?: number };
export type MachineJob = { id: string; target: string; status: string; tool: string; createdAt?: string | number };
export type MachineMcp = { target: string; ref: string; name: string; status: string; parentId?: string; enabled?: boolean; transport?: string; machineId?: string; configured?: boolean; registered?: boolean; toolsCount?: number };
export type MachineOverview = { machines: Machine[]; registered: MachineMcp[]; jobs: MachineJob[] | null; canonical?: boolean; complete?: boolean; displayRevision?: number };
export type MachineMcpInventory = { servers: MachineMcp[]; complete: boolean };
export type ResourceGauge = { label: string; percent: number | null; value: string; detail: string };

function record(value: unknown): Record<string, unknown> | null {
  return value !== null && typeof value === "object" && !Array.isArray(value) ? value as Record<string, unknown> : null;
}
const text = (value: unknown) => typeof value === "string" ? value.trim() : "";
const finite = (value: unknown): value is number => typeof value === "number" && Number.isFinite(value);

function buildNumber(value: unknown): number | undefined {
  const build = typeof value === "string" && /^[1-9]\d*$/.test(value) ? Number(value) : value;
  return finite(build) && Number.isSafeInteger(build) && build > 0 ? build : undefined;
}

export function reportedBuildLabel(component: string, value: unknown, current: boolean, target?: number): string {
  const build = buildNumber(value);
  if (!build) return t("machineData.version-unknown", { v0: component });
  if (!current) return t("machineData.when-last-seen", { v0: component, v1: String(build) });
  return `${component} ${build}` + (target && build < target ? t("machineData.update-to", { v0: String(target) }) : "");
}

export function parseRuntimeOverview(body: Record<string, unknown>) {
  const shells = new Map<string, { build: number; current: boolean }>();
  for (const item of Array.isArray(body.servers) ? body.servers : []) {
    const row = record(item);
    const id = text(row?.server_id);
    const build = buildNumber(record(row?.meta)?.build_version);
    if (row && id.startsWith("shell:") && build) {
      shells.set(id, { build, current: row.status === "online" && finite(row.last_seen) && row.last_seen > 0 });
    }
  }
  return { hub: buildNumber(record(body.build)?.build_version), shells };
}

export function machineRuntime(machine: Machine, overview: ReturnType<typeof parseRuntimeOverview> | null, stale: boolean) {
  const active = machine.primaryAvailable !== false;
  const current = !stale && active && machine.status === "online";
  const shell = active ? overview?.shells.get(machine.primaryTarget ?? machine.id) : undefined;
  const shellCurrent = current && (machine.shellBuild ? !!machine.lastSeen : !!shell?.current);
  const version = (name: string, build: number | undefined, confirmed: boolean) => {
    const label = reportedBuildLabel(name, build, confirmed, machine.targetBuild);
    return confirmed && !machine.targetBuild && build && overview?.hub && build < overview.hub
      ? t("machineData.older-than-the-hub", { v0: label }) : label;
  };
  const reasons: Record<string, string> = {
    draining: t("machineData.the-node-is-shutting-down"),
    disabled: t("machineData.the-node-is-disabled-and"),
    awaiting_approval: t("machineData.the-connection-is-waiting-for"),
    auth_required: t("machineData.sign-in-is-required-to"),
    failed: t("machineData.connection-failed-the-node-gave"),
    stale: t("machineData.the-node-has-not-responded"),
    offline: machine.statusSource === "authenticated_membership" && machine.lifecycle === "ready"
      ? t("machineData.the-node-s-connectivity-confirmation")
      : machine.lastSeen ? t("machineData.the-node-is-not-responding") : t("machineData.connectivity-has-not-been-confirmed"),
  };
  return {
    hub: version(t("machineData.hub"), machine.hubBuild, current && !!machine.lastSeen),
    shell: version(t("machineData.client"), machine.shellBuild ?? shell?.build, shellCurrent),
    reason: stale || !active ? undefined : machine.statusReason || (current ? undefined : reasons[machine.status] || t("machineData.the-node-s-availability-has")),
  };
}
const number = (value: number) => new Intl.NumberFormat(locale(), { maximumFractionDigits: 1 }).format(value);

/** Resolve a registered child against the longest *known* shell id. A prefix
 * such as host-1 must never absorb host-10 or another known nested id. */
export function machineForTarget(target: string, machines: readonly Machine[], parentId?: string): string | null {
  if (machines.some((machine) => machine.targets !== undefined)) {
    return machines.find((machine) => machine.targets?.includes(target))?.id ?? null;
  }
  if (parentId && machines.some((machine) => machine.id === parentId)) return parentId;
  return [...machines].sort((a, b) => b.id.length - a.id.length)
    .find((machine) => target === machine.id || target === `file:${machine.id.slice(6)}` || target === `control:${machine.id.slice(6)}` || target.startsWith(`mcp:${machine.id}:`))?.id ?? null;
}

function parseMcp(row: Record<string, unknown>, machineId?: string): MachineMcp | null {
  const rawId = text(row.server_id);
  const parentId = text(row.parent_server_id);
  if (["hub", "virtual_shell", "virtual_file", "virtual_control", "virtual_mcp"].includes(text(row.kind)) || ["hub_core", "hub_virtual_mcp"].includes(text(row.registry_category)) || /^(shell|file|control):/.test(rawId) || rawId === "hub") return null;
  const ref = text(row.ref) || rawId;
  if (!ref) return null;
  const localConfig = row.kind === "child_mcp_config" || row.registry_category === "node_child_config";
  const target = rawId.startsWith("mcp:") || (rawId && parentId && !localConfig) ? rawId : machineId ? `mcp:${machineId}:${ref}` : rawId;
  if (!target.startsWith("mcp:") && !parentId) return null;
  // A scoped supervisor response cannot reassign a registered child to another
  // machine. Its canonical target must still belong to the requested parent.
  if (machineId && (parentId ? parentId !== machineId : rawId.startsWith("mcp:") && !rawId.startsWith(`mcp:${machineId}:`))) return null;
  return {
    target, ref, name: text(row.name) || ref, status: row.enabled === false ? "disabled" : text(row.status) || "unknown",
    ...(parentId ? { parentId } : {}),
    ...(typeof row.enabled === "boolean" ? { enabled: row.enabled } : {}),
    ...(text(row.transport) ? { transport: text(row.transport) } : {}),
  };
}

/** The server has already resolved enrolled identity and explicit child ownership.
 * Keep registration IDs marked unverified; never re-group them by hostname. */
function parseCanonicalMachines(body: Record<string, unknown>): MachineOverview {
  if (!Array.isArray(body.machines)) throw new Error(t("machineData.no-machine-data"));
  const targetMap = record(body.target_to_machine);
  if (!targetMap) throw new Error(t("machineData.no-machine-target-data"));
  const seen = new Set<string>();
  const registered: MachineMcp[] = [];
  const machines = body.machines.map((value): Machine => {
    const row = record(value);
    const id = text(row?.machine_id);
    const primary = text(row?.primary_target);
    if (!row || !id || seen.has(id) || !primary.startsWith("shell:") || !Array.isArray(row.targets) || !Array.isArray(row.children)) throw new Error(t("machineData.invalid-machine-record"));
    seen.add(id);
    const targets = row.targets.filter((target): target is string => typeof target === "string" && targetMap[target] === id);
    if (targets.length !== row.targets.length) throw new Error(t("machineData.a-target-belongs-to-more"));
    const catalog = record(row.catalog);
    const countBody = record(row.counts);
    const completeBody = record(row.counts_complete);
    const counts = Object.fromEntries(["configured", "enabled", "registered", "ready", "failed", "auth_required"].map((key) => {
      const count = countBody?.[key];
      return [key, finite(count) && count >= 0 && Number.isInteger(count) ? count : null];
    })) as MachineCounts;
    for (const raw of row.children) {
      const child = record(raw);
      const target = text(child?.target), ref = text(child?.ref);
      if (!child || !target || !ref || child.machine_id !== id) throw new Error(t("machineData.invalid-mcp-association-with-a"));
      registered.push({ target, ref, name: text(child.name) || ref, status: text(child.status) || "unknown",
        machineId: id, parentId: text(child.parent_target), configured: child.configured === true, registered: child.registered === true,
        ...(typeof child.enabled === "boolean" ? { enabled: child.enabled } : {}),
        ...(text(child.transport) ? { transport: text(child.transport) } : {}),
        ...(finite(child.tools_count) ? { toolsCount: child.tools_count } : {}) });
    }
    const alias = row.identity_verified === true ? text(row.display_alias) : "", reportedName = text(row.name).replace(/^Shell:\s*/, "") || primary;
    return { id, name: alias || reportedName, reportedName, status: text(row.status) || "unknown",
      lifecycle: text(row.lifecycle), statusReason: text(row.status_reason),
      hubBuild: buildNumber(row.hub_build_version), shellBuild: buildNumber(row.shell_build_version), targetBuild: buildNumber(row.target_build_version),
      nodeCount: Array.isArray(row.node_ids) ? row.node_ids.length : 0,
      ...(row.identity_verified === true && text(row.computer_hint) ? { computerHint: text(row.computer_hint) } : {}),
      ...(text(row.hostname) ? { hostname: text(row.hostname) } : {}),
      ...(row.identity_verified === true && /^p[0-9a-f]{64}$/.test(text(row.physical_machine_id)) ? { physicalId: text(row.physical_machine_id) } : {}),
      ...(row.identity_verified === true && row.physical_machine_source === "owner_confirmed" ? { physicalSource: "owner_confirmed" } : {}),
      ...(alias ? { displayAlias: alias } : {}),
      primaryTarget: primary, primaryAvailable: row.primary_available === true, identityVerified: row.identity_verified === true, targets,
      aliases: Array.isArray(row.aliases) ? row.aliases.map((item) => text(record(item)?.target)).filter(Boolean) : [],
      counts, countsComplete: Object.fromEntries(Object.keys(counts).map((key) => [key, completeBody?.[key] === true])),
      catalogComplete: catalog?.complete === true, catalogFresh: catalog?.fresh === true,
      ...(finite(row.last_seen) && row.last_seen > 0 ? { lastSeen: row.last_seen } : {}), statusSource: text(row.status_source) };
  });
  const rev = body.display_revision;
  return { machines, registered, jobs: null, canonical: true, complete: record(body.coverage)?.complete === true,
    ...(finite(rev) && Number.isSafeInteger(rev) && rev >= 0 ? { displayRevision: rev } : {}) };
}

/** Preserve unavailable jobs separately from a confirmed empty array. */
export function parseMachineOverview(value: unknown): MachineOverview {
  const body = record(value);
  if (body?.schema === "gptadmin.machines/v1") return parseCanonicalMachines(body);
  if (!body || !Array.isArray(body.servers)) throw new Error(t("machineData.no-machine-data"));
  const rows = body.servers.map(record);
  if (rows.some((row) => row === null)) throw new Error(t("machineData.invalid-machine-list"));
  const machines = new Map<string, Machine>();
  const registered = new Map<string, MachineMcp>();
  for (const row of rows) {
    if (!row) continue;
    const id = text(row.server_id);
    if (id.startsWith("shell:") && id.length > 6) machines.set(id, { id, name: friendlyServerName(id, text(row.name) || undefined), status: text(row.status) || "unknown",
      ...(finite(row.last_seen) && row.last_seen > 0 ? { lastSeen: row.last_seen } : {}) });
    if (id.startsWith("mcp:") || text(row.parent_server_id)) {
      const mcp = parseMcp(row);
      if (mcp) registered.set(mcp.target, mcp);
    }
  }
  const jobBody = record(body.jobs);
  const jobRows = jobBody && Array.isArray(jobBody.recent) ? [...jobBody.recent, ...(Array.isArray(jobBody.background) ? jobBody.background : [])] : null;
  const jobs = jobRows === null ? null : new Map<string, MachineJob>();
  for (const value of jobRows ?? []) {
    const row = record(value);
    if (!row) continue;
    const id = text(row.job_id) || text(row.task_id);
    const target = text(row.server_id) || text(row.server);
    if (!id || !target) continue;
    jobs?.set(id, {
      id, target, status: text(row.status), tool: text(row.tool_name) || t("machineData.no-data"),
      ...(typeof row.created_at === "string" || finite(row.created_at) ? { createdAt: row.created_at } : {}),
    });
  }
  return { machines: [...machines.values()], registered: [...registered.values()], jobs: jobs === null ? null : [...jobs.values()] };
}

export function parseMachineMcpInventory(value: unknown, machineId: string): MachineMcpInventory {
  const body = record(value);
  if (!body || body.ok === false) throw new Error(t("machineData.the-mcp-list-is-unavailable"));
  const envelope = body.response === undefined ? body : record(body.response);
  if (!envelope || !Array.isArray(envelope.servers)) throw new Error(t("machineData.no-mcp-data-for-this"));
  const servers = new Map<string, MachineMcp>();
  let identifiable = true;
  for (const value of envelope.servers) {
    const row = record(value);
    const mcp = row && parseMcp(row, machineId);
    if (!mcp) { identifiable = false; continue; }
    servers.set(mcp.target, mcp);
  }
  return { servers: [...servers.values()], complete: envelope.complete === true && identifiable };
}

/** The supervisor's configuration and the registry's runtime status are separate
 * observations. Keep both sets of children; prefer runtime status when known. */
export function mergeMachineMcps(machineId: string, machines: readonly Machine[], registered: readonly MachineMcp[], inventory: MachineMcpInventory | null): MachineMcp[] {
  if (machines.some((machine) => machine.targets !== undefined)) return registered.filter((row) => row.machineId === machineId);
  const registeredParents = new Map(registered.filter((row) => row.parentId).map((row) => [row.target, row.parentId]));
  const rows = new Map((inventory?.servers ?? []).filter((row) => machineForTarget(row.target, machines, registeredParents.get(row.target) ?? row.parentId) === machineId).map((row) => [row.target, row]));
  for (const row of registered) {
    if (machineForTarget(row.target, machines, row.parentId) !== machineId) continue;
    const config = rows.get(row.target);
    rows.set(row.target, config ? { ...config, ...(row.parentId ? { parentId: row.parentId } : {}), status: config.enabled === false ? "disabled" : config.status === "awaiting_approval" ? config.status : row.status, name: config.name || row.name } : row);
  }
  return [...rows.values()];
}

export function filterMachineMcps(rows: readonly MachineMcp[], query: string, catalog: ProfileToolCatalog | null): MachineMcp[] {
  const needle = query.trim().toLocaleLowerCase(locale());
  if (!needle) return [...rows];
  return rows.filter((row) => [row.name, row.ref, row.target, row.transport ?? "", ...(catalog?.sources.find((source) => source.target === row.target)?.tools.map((tool) => tool.name) ?? [])]
    .some((value) => value.toLocaleLowerCase(locale()).includes(needle)));
}

export function machineToolCount(row: MachineMcp, catalog: ProfileToolCatalog | null): { count: number; cached: boolean; truncated: boolean } | null {
  const source = catalog?.sources.find((source) => source.target === row.target);
  if (!source || (source.tools.length === 0 && source.cache_status !== "built_in")) return null;
  return { count: source.tools.length, cached: source.cache_status === "last_known", truncated: catalog?.truncated ?? false };
}

export function runningMachineJobs(jobs: readonly MachineJob[] | null, machineId: string, machines: readonly Machine[], mcps: readonly MachineMcp[]): MachineJob[] | null {
  if (jobs === null) return null;
  const childParents = new Map(mcps.filter((row) => row.parentId).map((row) => [row.target, row.parentId]));
  return jobs.filter((job) => job.status === "running" && machineForTarget(job.target, machines, childParents.get(job.target)) === machineId);
}

export function machineStatusLabel(status: string): string {
  const labels: Record<string, string> = { online: t("machineData.online"), ready: t("machineData.ready"), auth_required: t("machineData.sign-in-required"), draining: t("machineData.shutting-down"), offline: t("machineData.offline"), stale: t("machineData.not-responding-recently"), failed: t("machineData.error"), configured: t("machineData.configured"), awaiting_approval: t("machineData.awaiting-approval"), disabled: t("machineData.disabled"), unknown: t("machineData.unknown-status") };
  return labels[status] || t("machineData.unknown-status");
}

export function resourceGauges(summary: ServerResourceSummary | null): ResourceGauge[] {
  const cpu = summary?.cpu;
  const cpuPercent = cpu && cpu.status !== "unavailable" && finite(cpu.utilization_percent) && cpu.utilization_percent >= 0 && cpu.utilization_percent <= 100 ? cpu.utilization_percent : null;
  const gauges: ResourceGauge[] = [{ label: "CPU", percent: cpuPercent, value: cpuPercent === null ? t("machineData.no-data") : `${number(cpuPercent)}%`, detail: cpu && finite(cpu.cores) && cpu.cores > 0 ? t("machineData.cores", { v0: cpu.cores }) : "" }];
  for (const [label, resource] of [[t("machineData.memory"), summary?.memory], [t("machineData.disk"), summary?.root_filesystem]] as const) {
    const total = resource?.total_bytes;
    const used = resource?.used_bytes;
    const known = resource && resource.status !== "unavailable" && finite(total) && total > 0 && finite(used) && used >= 0 && used <= total;
    const percent = known ? used / total * 100 : null;
    gauges.push({ label, percent, value: percent === null ? t("machineData.no-data") : `${number(percent)}%`, detail: known ? t("machineData.of-gib", { v0: number(used / 1024 ** 3), v1: number(total / 1024 ** 3) }) : "" });
  }
  return gauges;
}
