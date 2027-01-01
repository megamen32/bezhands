import { locale, t, type MessageKey } from "./i18n";
import { useCallback, useEffect, useState } from "react";
import { getAccessProfiles, type AccessProfile } from "./api";
import SecretForm, { type SecretFormMode } from "./SecretForm";
import SecretReveal from "./SecretReveal";
import V2Dialog from "./V2Dialog";
import { vault, type SecretItem, type VaultFields, type VaultState } from "./vault";
import "./SecretsScreen.css";

const titleOf = (item: SecretItem) => item.name || item.label;

/** Every word of the query must occur in the name, site or account. */
function matches(item: SecretItem, query: string) {
  const text = [item.name, item.label, item.account, ...(item.scope ?? [])].join(" ").toLowerCase();
  return query.toLowerCase().split(/\s+/).every((word) => text.includes(word));
}

function audienceOf(item: SecretItem, sets: Record<string, string>, profiles: AccessProfile[]): string {
  if (item.source === "bitwarden") return t("secrets.bitwarden-audience");
  if (item.visibility === "sets") return t("secrets.sets", { sets: item.sets?.map((id) => sets[id] || t("secrets.removed-set")).join(", ") ?? "—" });
  if (item.visibility === "decoy") return t("secrets.decoy-audience");
  if (item.visibility === "chat") return t("secrets.chat-audience");
  if (item.visibility === "shared") return t("secrets.shared-audience");
  return t("secrets.profile-audience", { name: profiles.find((profile) => profile.id === item.profile_id)?.name || item.profile_id || "—" });
}

const refusals: Partial<Record<number, MessageKey>> = {
  400: "secrets.invalid-write",
  403: "secrets.sign-in",
  409: "secrets.conflict",
};
const refusal = (status: unknown): MessageKey => refusals[Number(status)] ?? "secrets.operation-failed";

export default function SecretsScreen() {
  const [data, setData] = useState<VaultState>({});
  const [profiles, setProfiles] = useState<AccessProfile[]>([]);
  const [busy, setBusy] = useState(true);
  const [error, setError] = useState<MessageKey | null>(null);
  const [notice, setNotice] = useState("");
  const [query, setQuery] = useState("");
  const [form, setForm] = useState<SecretFormMode | null>(null);
  const [revealed, setRevealed] = useState<SecretItem | null>(null);
  const [removing, setRemoving] = useState<{ title: string; text: string; action: string; fields: VaultFields; done: string } | null>(null);
  const items = data.items ?? [], sets = data.sets ?? {};
  const shown = items.filter((item) => matches(item, query.trim()));
  const closeReveal = useCallback(() => setRevealed(null), []);

  useEffect(() => {
    let active = true;
    Promise.all([vault("list"), getAccessProfiles()]).then(([result, available]) => {
      if (active) { setData(result); setProfiles(available); }
    }).catch((status) => { if (active) setError(status === 403 ? "secrets.sign-in" : "secrets.vault-unavailable"); })
      .finally(() => { if (active) setBusy(false); });
    return () => { active = false; };
  }, []);

  async function run(action: string, fields: VaultFields, done: string) {
    setBusy(true); setError(null); setNotice("");
    try { setData(await vault(action, fields)); setForm(null); setRemoving(null); setNotice(done); }
    catch (status) { setError(refusal(status)); setRemoving(null); }
    finally { setBusy(false); }
  }

  return <section className="v2-page">
    <header className="v2-page-header"><h1>{t("nav.secrets")}</h1>{data.items && <div className="v2-header-actions">
      {items.length > 0 && <label className="v2-search"><span className="v2-visually-hidden">{t("secrets.search")}</span><input type="search" value={query} placeholder={t("secrets.search-placeholder")} onChange={(event) => setQuery(event.target.value)} /></label>}
      <button className="v2-button v2-primary" type="button" disabled={busy} onClick={() => { setError(null); setForm({ kind: "add" }); }}>{t("secrets.add")}</button>
    </div>}</header>
    <p className="v2-lede">{t("secrets.description")}</p>
    {error && !form && <p role="alert" className="v2-error">{t(error)}</p>}
    {notice && <p role="status" className="v2-success">{notice}</p>}
    {busy && !data.items && <p role="status" className="v2-card v2-loading">{t("secrets.loading")}</p>}
    {data.items && !items.length && <section className="v2-card"><h2>{t("secrets.empty")}</h2><p className="v2-empty">{t("secrets.empty-hint")}</p></section>}
    {items.length > 0 && <section className="v2-card secrets-list" aria-label={t("secrets.list")}>
      <p className="v2-muted" role="status">{query.trim() ? t("secrets.search-count", { shown: shown.length, total: items.length }) : t("secrets.total", { count: items.length })}</p>
      {!shown.length && <p className="v2-empty">{t("secrets.no-results", { query: query.trim() })} <button className="v2-text-button" type="button" onClick={() => setQuery("")}>{t("secrets.show-all")}</button></p>}
      {shown.map((item) => <article key={item.secret_ref}>
        <div className="secrets-copy"><h2>{titleOf(item)}</h2>
          {(item.scope?.length || item.account) && <p>{[item.scope?.join(", "), item.account].filter(Boolean).join(" · ")}</p>}
          <p className="v2-muted">{audienceOf(item, sets, profiles)}</p>
          {item.sync_problem && <p className="v2-notice">{t("secrets.sync-problem", { detail: item.sync_problem })}</p>}
          <p className="v2-muted">{t("secrets.saved-on", { date: new Date(item.created_at).toLocaleString(locale(), { dateStyle: "long", timeStyle: "short" }) })}</p></div>
        <div className="secrets-actions">
          <button className="v2-button" type="button" disabled={busy} onClick={() => setRevealed(item)}>{t("secrets.reveal")}</button>
          {item.visibility === "profile" && !profiles.some((profile) => profile.id === item.profile_id) ? <span className="v2-notice">{t("secrets.no-profile")}</span>
            : <button className="v2-text-button" type="button" disabled={busy} onClick={() => { setError(null); setForm({ kind: "replace", item }); }}>{t("secrets.replace")}</button>}
          {["shared", "sets"].includes(item.visibility) && !item.source && <button className="v2-text-button" type="button" disabled={busy} onClick={() => { setError(null); setForm({ kind: "update", item }); }}>{t("secretForm.name-and-access")}</button>}
          {!item.source && <button className="v2-text-button v2-danger" type="button" disabled={busy} onClick={() => setRemoving({ title: t("secrets.delete-secret", { name: titleOf(item) }), text: t("secrets.delete-warning"), action: "delete", fields: { ref: item.secret_ref, confirm: true }, done: t("secrets.deleted-secret", { name: titleOf(item) }) })}>{t("secrets.delete")}</button>}
        </div>
        <SecretHistory reference={item.secret_ref} />
      </article>)}
    </section>}
    {data.items && <details className="v2-card secrets-sets"><summary>{Object.keys(sets).length ? t("secrets.set-count", { count: Object.keys(sets).length }) : t("secrets.set-list")}</summary>
      <p className="v2-muted">{t("secrets.set-description")} <a href="#clients">{t("secrets.assign-set-link")}</a></p>
      <form className="secrets-new-set" onSubmit={(event) => {
        event.preventDefault(); const input = event.currentTarget.querySelector("input")!, name = input.value.trim();
        void run("create_set", { name, confirm: true }, t("secrets.set-created", { name })); input.value = "";
      }}><label>{t("secrets.new-set")}<input required maxLength={100} placeholder={t("secrets.set-example")} /></label><button className="v2-button" disabled={busy}>{t("secrets.create-set")}</button></form>
      <ul>{Object.entries(sets).map(([id, name]) => <li key={id}><span>{name}</span><button className="v2-text-button v2-danger" type="button" disabled={busy} onClick={() => setRemoving({ title: t("secrets.delete-set", { name }), text: t("secrets.delete-set-warning"), action: "delete_set", fields: { secret_set: id, confirm: true }, done: t("secrets.set-deleted", { name }) })}>{t("secrets.delete-set-button")}</button></li>)}</ul>
    </details>}
    {form && <SecretForm mode={form} sets={sets} busy={busy} error={error ? t(error) : ""} onClose={() => setForm(null)} onSubmit={(action, fields) => void run(action, fields, action === "add" ? t("secrets.secret-saved", { name: String(fields.name ?? "") }) : action === "update" ? t("secrets.changes-saved") : t("secrets.value-saved"))} />}
    {revealed && <SecretReveal reference={revealed.secret_ref} name={titleOf(revealed)} onClose={closeReveal} />}
    {removing && <V2Dialog title={removing.title} busy={busy} onClose={() => setRemoving(null)}><p>{removing.text}</p><div className="v2-dialog-actions"><button className="v2-button" type="button" disabled={busy} onClick={() => setRemoving(null)}>{t("secretForm.cancel")}</button><button className="v2-button v2-danger" type="button" disabled={busy} onClick={() => void run(removing.action, removing.fields, removing.done)}>{t("secrets.confirm-delete")}</button></div></V2Dialog>}
  </section>;
}

type Usage = { time: string; actor: string; method: string; destination: string; command: string; outcome: string };
type History = { events: Usage[]; last_use: string; tracking_since: string; coverage: string };
const when = (value: string) => new Date(value).toLocaleString(locale(), { dateStyle: "short", timeStyle: "short" });

function SecretHistory({ reference }: { reference: string }) {
  const [history, setHistory] = useState<History | null>(null);
  const [error, setError] = useState(false);
  return <details className="secrets-history" onToggle={(event) => {
    if (!event.currentTarget.open) return;
    setError(false);
    void vault<History>("history", { ref: reference }).then(setHistory).catch(() => setError(true));
  }}><summary>{t("secrets.usage")}</summary>
    {error ? <p role="alert">{t("secrets.usage-unavailable")}</p> : history && <>
      <p>{history.last_use ? t("secrets.last-use", { date: when(history.last_use) }) : t("secrets.no-use-recorded", { date: when(history.tracking_since) })}</p>
      {history.coverage === "incomplete" && <p className="v2-muted">{t("secrets.usage-incomplete")}</p>}
      {history.events.length > 0 && <ul>{history.events.map((row, index) => <li key={index}>{when(row.time)} · {row.method === "environment" ? t("secrets.usage-command") : row.method} · {t("secrets.usage-connection", { id: row.actor })} · {row.outcome === "completed" ? t("secrets.usage-done") : row.outcome}</li>)}</ul>}
      {history.events.length > 0 && <p className="v2-muted">{t("secrets.usage-fingerprints")}</p>}
    </>}
  </details>;
}
