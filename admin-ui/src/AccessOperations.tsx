import { locale, t } from "./i18n";
import { useEffect, useRef, useState } from "react";

type Operation = { operation_id: string; actor: string; action: string; target: string; status: string; started_at: string; http_status?: number };
function description(operation: Operation): string {
  if (operation.target.includes("access-profiles")) return t("operations.save-profile");
  if (operation.target.includes("client-bindings")) return operation.action === "DELETE" ? t("operations.unassign-profile") : t("operations.assign-profile");
  if (operation.target.includes("issue-token")) return t("operations.create-connection");
  if (operation.target.includes("/rotate")) return t("operations.rotate-connection");
  if (operation.target.includes("/clients/")) return t("operations.revoke-connection");
  return operation.action;
}

/** What was changed; the address of a new connection names no object. */
const objectOf = (operation: Operation) => operation.target.includes("issue-token") ? "" : operation.target.replace(/\/rotate$/, "").split("/").pop();

export default function AccessOperations() {
  const [operations, setOperations] = useState<Operation[]>([]);
  const [offset, setOffset] = useState(0);
  const [total, setTotal] = useState(0);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [revision, setRevision] = useState(0);
  const request = useRef(0);
  useEffect(() => {
    const current = ++request.current;
    const controller = new AbortController();
    setLoading(true); setError("");
    void fetch(`/admin/api/operations?limit=50&offset=${offset}`, { credentials: "same-origin", signal: controller.signal, headers: { Accept: "application/json" } })
      .then(async (response) => {
        if (!response.ok) throw new Error(t("operations.history-http-error", { status: response.status }));
        const data = await response.json() as { operations?: Operation[]; total?: number };
        if (!Array.isArray(data.operations) || typeof data.total !== "number") throw new Error(t("operations.invalid-history"));
        if (request.current === current) { setOperations(data.operations); setTotal(data.total); }
      }).catch((reason: unknown) => { if (!controller.signal.aborted && request.current === current) setError(reason instanceof Error ? reason.message : t("operations.load-failed")); })
      .finally(() => { if (!controller.signal.aborted && request.current === current) setLoading(false); });
    return () => controller.abort();
  }, [offset, revision]);
  return <><header className="topbar"><div><h1>{t("nav.access-changes")}</h1></div><button className="button secondary" onClick={() => setRevision((value) => value + 1)}>{t("operations.refresh")}</button></header>
    <div className="content-wrap"><p className="lede">{t("operations.description")} <a href="#calls">{t("operations.view-commands")}</a></p>
      {error && <p role="alert">{error}</p>}
      {loading && <p role="status">{t("operations.loading")}</p>}
      {!loading && !error && operations.length === 0 && <p>{t("operations.empty")}</p>}
      {operations.length > 0 && <section className="card" style={{ overflowX: "auto", padding: 20 }}><table><thead><tr><th>{t("operations.when")}</th><th>{t("operations.action")}</th><th>{t("operations.object")}</th><th>{t("operations.actor")}</th><th>{t("operations.result")}</th></tr></thead><tbody>{operations.map((operation) => <tr key={operation.operation_id}><td>{new Date(operation.started_at).toLocaleString(locale())}</td><td>{description(operation)}</td><td>{objectOf(operation) && <code>{objectOf(operation)}</code>}<details><summary>{t("operations.id")}</summary><code>{operation.operation_id}</code></details></td><td>{operation.actor}</td><td>{operation.status === "completed" ? t("operations.done") : operation.status === "failed" ? (operation.http_status ? t("operations.failed-status", { status: operation.http_status }) : t("format.error")) : t("operations.verify")}</td></tr>)}</tbody></table></section>}
      <div className="button-row" style={{ marginTop: 16 }}><button className="button secondary" disabled={offset === 0 || loading} onClick={() => setOffset(Math.max(0, offset - 50))}>{t("operations.newer")}</button><span>{t("operations.total", { count: total })}</span><button className="button secondary" disabled={offset + 50 >= total || loading} onClick={() => setOffset(offset + 50)}>{t("operations.older")}</button></div>
    </div></>;
}
