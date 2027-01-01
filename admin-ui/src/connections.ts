import { t } from "./i18n";
import type { ClientInventoryItem } from "./api";

export type Connection = ClientInventoryItem & {
  label: string;
  credentials: ClientInventoryItem[];
  registered: boolean;
};

export function shortId(id: string): string {
  const value = id.replace(/^gptadmin-/, "");
  return value.length > 20 ? `${value.slice(0, 10)}…${value.slice(-6)}` : value;
}

const nameless = (id: string) => t("connectionNames.application", { v0: id.slice(-6) });

/** An empty new name brings back the default one: the application and the end of the id. */
export function renamed(connection: Connection, alias: string): Connection {
  const app = connection.display?.app ?? t("connectionNames.application-2");
  const label = alias || `${app} · ${connection.id.slice(-6)}`;
  return { ...connection, bootstrap_label: alias, label, display: { ...connection.display, app, name: label, named: Boolean(alias) } };
}

/** What the owner sees next to the name: which application it is, when the name does not say it. */
export function appLabel(connection: Connection): string {
  const { app = "", site = "", named = false } = connection.display ?? {};
  if (connection.token_kind !== "oauth") return t("connectionNames.token");
  const from = site && site !== app && !["localhost", "127.0.0.1", "::1"].includes(site) ? site : "";
  return [named ? app : "", from].filter(Boolean).join(" · ");
}

const lastTouched = (connection: Connection) => connection.last_seen_at ?? 0;

// Legacy history stays on the registration unless the issuer bound it explicitly.
export function logicalConnections(records: ClientInventoryItem[]): Connection[] {
  const oauth = new Map<string, Connection>();
  const result: Connection[] = [];
  for (const record of records) {
    if (record.token_kind === "oauth") {
      oauth.set(record.client_id, { ...record, id: record.client_id, label: record.display?.name ?? nameless(record.client_id), credentials: [], registered: true });
    } else if (record.token_kind !== "oauth_refresh") {
      result.push({ ...record, label: record.display?.name ?? record.client_id, credentials: [], registered: true });
    }
  }
  for (const record of records.filter((item) => item.token_kind === "oauth_refresh")) {
    const id = record.oauth_binding_id || record.client_id;
    let connection = oauth.get(id);
    if (!connection) {
      connection = { ...record, id, token_kind: "oauth", status: "unregistered", role: "client", profile_id: null, label: nameless(id), credentials: [], registered: false };
      oauth.set(id, connection);
    }
    connection.credentials.push(record);
  }
  for (const connection of oauth.values()) {
    connection.credentials.sort((a, b) => (b.issued_at ?? 0) - (a.issued_at ?? 0) || a.id.localeCompare(b.id));
    result.push(connection);
  }
  return result.sort((a, b) => Number(a.unfinished ?? false) - Number(b.unfinished ?? false) || lastTouched(b) - lastTouched(a) || a.label.localeCompare(b.label) || a.id.localeCompare(b.id));
}
