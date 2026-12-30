import { expect, it } from "vitest";
import { appLabel, logicalConnections, renamed } from "./connections";
import type { ClientInventoryItem } from "./api";

const row = (id: string, kind: string): ClientInventoryItem => ({ id, client_id: "gptadmin-741d3194016e5b84199e3b12936e6aa9", token_kind: kind, status: "active", access_mode: null, profile_id: null, scope: null, redirect_uris: [], issued_at: 1, created_at: 1, expires_at: null, revoked_at: null });
it("keeps sibling histories with the explicitly bound connection", () => {
  const a = { ...row("a", "oauth"), client_id: "a", display: { name: "Work", app: "Claude", named: true } };
  const b = { ...row("b", "oauth"), client_id: "b", display: { name: "Personal", app: "ChatGPT", named: true } };
  const result = logicalConnections([a, b, { ...row("rotated", "oauth_refresh"), oauth_binding_id: "a" }]);
  expect(result.map(item => [item.label, item.credentials.map(value => value.id)])).toEqual([["Personal", []], ["Work", ["rotated"]]]);
});

it("shows one canonical OAuth connection, not eleven retired refresh records", () => {
  const registration = { ...row("gptadmin-741d3194016e5b84199e3b12936e6aa9", "oauth"), role: "client", display: { name: "ChatGPT · 6e6aa9", app: "ChatGPT", named: false } };
  const refreshes = Array.from({ length: 11 }, (_, i) => ({ ...row(`refresh-${i}`, "oauth_refresh"), status: "revoked", revoked_at: 2, role: "admin" }));
  const result = logicalConnections([...refreshes, registration]);
  expect(result).toHaveLength(1);
  expect(result[0].id).toBe(registration.client_id);
  expect(result[0].role).toBe("client"); // An obsolete token role must not be inherited.
  expect(result[0].credentials).toHaveLength(11);
  expect(result[0].label).toContain("ChatGPT");
  expect(result[0].registered).toBe(true);
});
it("does not turn orphaned refresh history into an editable registration", () => {
  const result = logicalConnections([row("orphan-refresh", "oauth_refresh")]);
  expect(result[0].registered).toBe(false);
  expect(result[0].status).toBe("unregistered");
});
it("keeps independently issued bearer connections distinct even with equal labels", () => {
  expect(logicalConnections([row("bearer-a", "durable"), row("bearer-b", "durable")])).toHaveLength(2);
});
it("puts the connection that was here last on top and unfinished sign-ins at the end", () => {
  const at = (id: string, last_seen_at: number | null, unfinished = false) => ({ ...row(id, "oauth"), client_id: id, last_seen_at, unfinished });
  expect(logicalConnections([at("never", null), at("half", 900, true), at("old", 100), at("fresh", 500)]).map((item) => item.id)).toEqual(["fresh", "old", "never", "half"]);
});
it("says which application is behind a name and restores the default name", () => {
  const [connection] = logicalConnections([{ ...row("x", "oauth"), client_id: "oauth-connection-abc123", bootstrap_label: "Рабочий", display: { name: "Рабочий", app: "Claude", site: "claude.ai", named: true } }]);
  expect(appLabel(connection)).toBe("Claude · claude.ai");
  expect(renamed(connection, "").label).toBe("Claude · abc123");
  expect(appLabel(renamed(connection, ""))).toBe("claude.ai");
});
