import { t } from "./i18n";
export type Call = {
  id: string; at: number; machine: string; machine_title?: string; target: string; tool: string; state: string; request: string;
  arguments?: unknown; shortened_bytes?: number; connection?: string; connection_name?: string; connection_app?: string; client?: string;
  session?: string; account?: string; exit_code?: number; error?: string; duration_ms?: number; answer_bytes?: number; answer?: string;
};
export type CallMachine = { machine: string; title?: string; problem: string; off?: boolean; bytes?: number; limit_bytes?: number; lost?: number };
export type CallsPage = { calls?: Call[]; next_cursor?: string; machines?: CallMachine[]; detail?: string };
export type CallsFilter = { q: string; machine: string; failed: boolean; connection: string; session: string };

export const noFilter: CallsFilter = { q: "", machine: "", failed: false, connection: "", session: "" };
export const callStates: Record<string, string> = { get completed() { return t("calls.done"); }, get failed() { return t("calls.error"); }, get running() { return t("calls.running"); }, get unknown() { return t("calls.no-completion-recorded"); } };
/** A call without a connection comes from this panel or from the hub itself. */
export const callerOf = (call: Call) => call.connection_name || call.client || t("calls.this-panel-or-the-hub");
export const outcomeClass = (call: Call) => call.state === "failed" ? "error" : call.state === "completed" ? "ok" : "running";

/** One wording for the Hub request and for the address of the page, so any view of the journal can be linked. */
export function callsQuery(filter: Partial<CallsFilter>): URLSearchParams {
  const params = new URLSearchParams();
  for (const key of ["q", "machine", "connection", "session"] as const) if (filter[key]) params.set(key, filter[key]);
  if (filter.failed) params.set("failed", "1");
  return params;
}

export function filterFromHash(hash: string): CallsFilter {
  const params = new URLSearchParams(hash.split("?")[1] ?? "");
  const text = (key: string) => params.get(key) ?? "";
  return { q: text("q"), machine: text("machine"), failed: params.get("failed") === "1", connection: text("connection"), session: text("session") };
}

export async function readCalls(filter: Partial<CallsFilter>, options: { cursor?: string; limit?: number; since?: number; signal?: AbortSignal } = {}): Promise<CallsPage> {
  const params = callsQuery(filter);
  params.set("limit", String(options.limit ?? 50));
  if (options.since) params.set("since", String(options.since));
  if (options.cursor) params.set("cursor", options.cursor);
  const response = await fetch("/admin/api/calls?" + params, { credentials: "same-origin", signal: options.signal });
  const page = await response.json().catch(() => ({})) as CallsPage;
  if (!response.ok) throw new Error(page.detail || t("calls.hub-returned-http") + response.status);
  return page;
}

const record = (value: unknown) => value !== null && typeof value === "object" && !Array.isArray(value) ? value as Record<string, unknown> : {};

/** The words of the answer alone: what a command printed, or what an MCP tool said, without the envelopes around it. */
export function answerText(receipt: unknown): string {
  const response = record(record(record(record(receipt).result).structuredContent).response);
  const result = record(record(response.structuredContent).result ?? response.structuredContent);
  const printed = [result.stdout, result.stderr].filter((part): part is string => typeof part === "string" && part !== "");
  if (printed.length) return printed.join("\n").trimEnd();
  const said = (Array.isArray(result.content) ? result.content : []).map((part) => record(part).text).filter((part): part is string => typeof part === "string");
  if (said.length) return said.join("\n");
  return typeof result.error === "string" ? result.error : "";
}
