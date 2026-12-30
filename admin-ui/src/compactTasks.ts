import { number, t } from "./i18n";
const queuePurposeLabels = { get diagnostics() { return t("compactTasks.diagnostics"); }, get development() { return t("compactTasks.development"); }, get maintenance() { return t("compactTasks.maintenance"); }, get backup() { return t("compactTasks.backup"); }, get automation() { return t("compactTasks.automation"); } } as const;
type QueuePurpose = keyof typeof queuePurposeLabels;
export type QueueContext = {
  initiator_status: "authenticated_connection" | "unknown";
  purpose_status: "not_recorded" | "declared";
  declared_purpose?: QueuePurpose;
  operation_class: "unknown";
  deadline_status: "unknown" | "current_owner_policy";
  queue_expires_at?: number;
};
export type CompactTask = {
  job_id: string; task_id: string; target: string; tool_name: string; status: string;
  created_at: number; queued_at?: number; started_at?: number; completed_at?: number; duration_ms?: number;
  machine_id?: string; revision: number; observed_at?: number; state_source?: string;
  caller: { client_id?: string; profile_id?: string; profile_version?: number; source?: string; connection_name?: string; connection_id?: string; profile_name?: string; native_session_status?: string; pid?: number; process_started_at_ms?: number };
  queue_context?: QueueContext;
  cancel: { supported: boolean; state: string; reason?: string };
};
export type TaskBucket = "all" | "active" | "queued" | "history";
export type CompactTaskFilters = { client_id?: string; machine_id?: string; pid?: string; target?: string; status?: string; bucket?: TaskBucket; task_id?: string; limit?: number; cursor?: string };
export type CompactTaskPage = {
  tasks: CompactTask[]; total: number; complete: boolean; next_cursor: string | null; observed_at?: number;
  coverage: { scope: string; complete: boolean; unknown_machine_total: number | null; active: number | null; queued: number | null; history: number | null };
};
const record = (value: unknown): Record<string, unknown> | null => value !== null && typeof value === "object" && !Array.isArray(value) ? value as Record<string, unknown> : null;
const text = (value: unknown) => typeof value === "string" ? value : "";
const finite = (value: unknown): value is number => typeof value === "number" && Number.isFinite(value);
// Allow only controlled declaration labels and the observed owner TTL.
// A generic command's effect remains unknown; never copy arbitrary metadata.
export function parseQueueContext(value: unknown): QueueContext {
  const row = record(value);
  const initiator = row?.initiator_status === "authenticated_connection" ? "authenticated_connection" : "unknown";
  const purpose = row?.declared_purpose;
  const declared = initiator === "authenticated_connection" && row?.purpose_status === "declared" && typeof purpose === "string" && Object.prototype.hasOwnProperty.call(queuePurposeLabels, purpose);
  const expiry = row?.queue_expires_at;
  const knownExpiry = row?.deadline_status === "current_owner_policy" && finite(expiry) && expiry > 0 && expiry <= 8640000000000;
  return { initiator_status: initiator, purpose_status: declared ? "declared" : "not_recorded",
    ...(declared ? { declared_purpose: purpose as QueuePurpose } : {}), operation_class: "unknown",
    deadline_status: knownExpiry ? "current_owner_policy" : "unknown", ...(knownExpiry ? { queue_expires_at: expiry } : {}) };
}
export function queueContextView(task: Pick<CompactTask, "queue_context" | "caller">) {
  const context = parseQueueContext(task.queue_context);
  return { initiator: context.initiator_status === "authenticated_connection" ? t("compactTasks.connection-verified") : t("compactTasks.initiator-not-verified"),
    purpose: context.declared_purpose ? t("compactTasks.reported-by-initiator") + queuePurposeLabels[context.declared_purpose] : t("compactTasks.not-specified"), operationClass: t("compactTasks.unknown"),
    deadline: context.queue_expires_at ? new Date(context.queue_expires_at * 1000).toISOString() + t("compactTasks.based-on-current-ttl") : t("compactTasks.not-recorded"),
    session: task.caller.native_session_status === "not_supplied" ? t("compactTasks.not-supplied") : task.caller.native_session_status === "client_declared" ? t("compactTasks.reported-not-verified") : t("compactTasks.not-recorded-2") };
}
export function parseCompactTask(value: unknown): CompactTask {
  const row = record(value), caller = record(row?.caller), cancel = record(row?.cancel);
  const id = text(row?.task_id) || text(row?.job_id);
  if (!row || !/^[a-zA-Z0-9._-]{1,256}$/.test(id) || !text(row.target) || !text(row.status) || !finite(row.revision) || !Number.isInteger(row.revision) || row.revision < 0 || !finite(row.created_at)) throw new Error(t("compactTasks.invalid-task-record"));
  const times = Object.fromEntries(["queued_at", "started_at", "completed_at", "duration_ms", "observed_at"].flatMap((key) => finite(row[key]) && row[key] >= 0 ? [[key, row[key]]] : []));
  return { job_id: id, task_id: id, target: text(row.target), tool_name: text(row.tool_name), status: text(row.status), revision: row.revision, created_at: row.created_at, ...times,
    ...(text(row.machine_id) ? { machine_id: text(row.machine_id) } : {}), state_source: text(row.state_source),
    queue_context: parseQueueContext(row.queue_context),
    caller: { ...(text(caller?.client_id) ? { client_id: text(caller?.client_id) } : {}), ...(text(caller?.profile_id) ? { profile_id: text(caller?.profile_id) } : {}), ...(finite(caller?.profile_version) ? { profile_version: caller.profile_version } : {}), source: text(caller?.source),
      connection_name: text(caller?.connection_name), connection_id: text(caller?.connection_id), profile_name: text(caller?.profile_name), native_session_status: text(caller?.native_session_status),
      ...(finite(caller?.pid) && finite(caller?.process_started_at_ms) ? {pid:caller.pid,process_started_at_ms:caller.process_started_at_ms} : {}) },
    cancel: { supported: cancel?.supported === true && row.revision > 0, state: text(cancel?.state) || "unknown", reason: text(cancel?.reason) } };
}
export function parseCompactTaskPage(value: unknown): CompactTaskPage {
  const body = record(value), coverage = record(body?.coverage);
  if (body?.schema !== "gptadmin.jobs/v2" || !Array.isArray(body.tasks) || !coverage || !finite(body.total) || body.total < 0 || !Number.isInteger(body.total)) throw new Error(t("compactTasks.no-reliable-task-list-is"));
  const count = (key: string) => { const bucket = record(coverage[key]); return bucket?.complete === true && finite(bucket.total) && bucket.total >= 0 ? bucket.total : null; };
  return { tasks: body.tasks.map(parseCompactTask), total: body.total, complete: body.complete === true, next_cursor: text(body.next_cursor) || null, ...(finite(body.observed_at) ? { observed_at: body.observed_at } : {}),
    coverage: { scope: text(coverage.scope), complete: coverage.complete === true, unknown_machine_total: finite(coverage.unknown_machine_total) ? coverage.unknown_machine_total : null, active: count("active"), queued: count("queued"), history: count("history") } };
}
export function compactTaskStatus(task: Pick<CompactTask, "status" | "cancel">): string {
  if (task.cancel.state === "requested" || task.status === "cancel_requested") return t("compactTasks.stop-requested");
  if (task.cancel.state === "cancelled_before_start") return t("compactTasks.canceled-before-starting");
  const labels: Record<string, string> = { running: t("compactTasks.running"), dispatching: t("compactTasks.dispatching-to-the-executor"), queued: t("compactTasks.queued"), queued_offline: t("compactTasks.waiting-for-connection"), input_required: t("compactTasks.waiting-for-input"), completed: t("compactTasks.completed"), failed: t("compactTasks.error"), cancelled: t("compactTasks.stopped") };
  return labels[task.status] || t("compactTasks.status-unavailable");
}
export function compactTaskDuration(task: CompactTask, now: number): string {
  if (!task.started_at || task.started_at <= 0) return t("compactTasks.not-started-yet");
  const elapsed = task.duration_ms ?? (task.completed_at ? (task.completed_at - task.started_at) * 1000 : now - task.started_at * 1000);
  if (!Number.isFinite(elapsed) || elapsed < 0) return t("compactTasks.no-data");
  const seconds = Math.floor(elapsed / 1000);
  return seconds < 60 ? t("compactTasks.duration-seconds", { seconds }) : t("compactTasks.duration-minutes", { minutes: number(Math.floor(seconds / 60)), seconds: number(seconds % 60) });
}
export function taskReceiptText(value: unknown): string {
  const chunks: string[] = [];
  const visit = (item: unknown, depth: number) => {
    if (depth > 20 || item === null || typeof item !== "object") return;
    if (Array.isArray(item)) { item.forEach((v) => visit(v, depth + 1)); return; }
    for (const [key, nested] of Object.entries(item)) {
      if (["stdout", "stderr", "text", "message"].includes(key) && typeof nested === "string") chunks.push(nested);
      else if (!["data", "blob", "base64", "arguments", "params"].includes(key)) visit(nested, depth + 1);
    }
  };
  visit(value, 0); return chunks.join("\n");
}
