import { locale } from "./i18n";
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
  if (item.source === "bitwarden") return "Из общей папки Bitwarden, доступен всем подключениям, которым разрешены секреты";
  if (item.visibility === "sets") return `Наборы: ${item.sets?.map((id) => sets[id] || "удалён").join(", ")}`;
  if (item.visibility === "decoy") return "Приманка, о чтении появится запись в журнале";
  if (item.visibility === "chat") return "Сохранён из чата, виден чатам с тем же входом";
  if (item.visibility === "shared") return "Доступен всем подключениям, которым разрешены секреты";
  return `Профиль «${profiles.find((profile) => profile.id === item.profile_id)?.name || item.profile_id}»`;
}

const refusals: Record<number, string> = {
  400: "Хаб не принял запись. Проверьте имя и значение.",
  403: "Вход в панель закончился. Обновите страницу и войдите снова.",
  409: "Секрет с таким именем уже есть, или запись изменилась в другом окне.",
};
const refusal = (status: unknown) => refusals[Number(status)] ?? "Хаб не выполнил операцию. Попробуйте ещё раз.";

export default function SecretsScreen() {
  const [data, setData] = useState<VaultState>({});
  const [profiles, setProfiles] = useState<AccessProfile[]>([]);
  const [busy, setBusy] = useState(true);
  const [error, setError] = useState("");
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
    }).catch((status) => { if (active) setError(status === 403 ? refusals[403] : "Хранилище секретов не отвечает. Обновите страницу чуть позже."); })
      .finally(() => { if (active) setBusy(false); });
    return () => { active = false; };
  }, []);

  async function run(action: string, fields: VaultFields, done: string) {
    setBusy(true); setError(""); setNotice("");
    try { setData(await vault(action, fields)); setForm(null); setRemoving(null); setNotice(done); }
    catch (status) { setError(refusal(status)); setRemoving(null); }
    finally { setBusy(false); }
  }

  return <section className="v2-page">
    <header className="v2-page-header"><h1>Секреты</h1>{data.items && <div className="v2-header-actions">
      {items.length > 0 && <label className="v2-search"><span className="v2-visually-hidden">Найти секрет</span><input type="search" value={query} placeholder="Имя, сайт или аккаунт" onChange={(event) => setQuery(event.target.value)} /></label>}
      <button className="v2-button v2-primary" type="button" disabled={busy} onClick={() => { setError(""); setForm({ kind: "add" }); }}>+ Добавить секрет</button>
    </div>}</header>
    <p className="v2-lede">Пароли и ключи, которыми пользуются агенты. Сами значения скрыты, посмотреть можно после пароля от панели.</p>
    {error && !form && <p role="alert" className="v2-error">{error}</p>}
    {notice && <p role="status" className="v2-success">{notice}</p>}
    {busy && !data.items && <p role="status" className="v2-card v2-loading">Загрузка…</p>}
    {data.items && !items.length && <section className="v2-card"><h2>Секретов пока нет</h2><p className="v2-empty">Добавьте пароль или ключ, и агент сможет пользоваться им, не видя самого значения.</p></section>}
    {items.length > 0 && <section className="v2-card secrets-list" aria-label="Список секретов">
      <p className="v2-muted" role="status">{query.trim() ? `Найдено: ${shown.length} из ${items.length}` : `Всего: ${items.length}`}</p>
      {!shown.length && <p className="v2-empty">По запросу «{query.trim()}» ничего не нашлось. <button className="v2-text-button" type="button" onClick={() => setQuery("")}>Показать все</button></p>}
      {shown.map((item) => <article key={item.secret_ref}>
        <div className="secrets-copy"><h2>{titleOf(item)}</h2>
          {(item.scope?.length || item.account) && <p>{[item.scope?.join(", "), item.account].filter(Boolean).join(" · ")}</p>}
          <p className="v2-muted">{audienceOf(item, sets, profiles)}</p>
          {item.sync_problem && <p className="v2-notice">Не обновляется из Bitwarden: {item.sync_problem}</p>}
          <p className="v2-muted">Сохранён {new Date(item.created_at).toLocaleString(locale(), { dateStyle: "long", timeStyle: "short" })}</p></div>
        <div className="secrets-actions">
          <button className="v2-button" type="button" disabled={busy} onClick={() => setRevealed(item)}>Показать значение</button>
          {item.visibility === "profile" && !profiles.some((profile) => profile.id === item.profile_id) ? <span className="v2-notice">Профиль удалён, доступ закрыт</span>
            : <button className="v2-text-button" type="button" disabled={busy} onClick={() => { setError(""); setForm({ kind: "replace", item }); }}>Заменить значение</button>}
          {["shared", "sets"].includes(item.visibility) && !item.source && <button className="v2-text-button" type="button" disabled={busy} onClick={() => { setError(""); setForm({ kind: "update", item }); }}>Имя и доступ</button>}
          {!item.source && <button className="v2-text-button v2-danger" type="button" disabled={busy} onClick={() => setRemoving({ title: `Удалить «${titleOf(item)}»?`, text: "Вернуть его будет нельзя. Агенты, которые им пользуются, получат отказ.", action: "delete", fields: { ref: item.secret_ref, confirm: true }, done: `Секрет «${titleOf(item)}» удалён.` })}>Удалить</button>}
        </div>
        <SecretHistory reference={item.secret_ref} />
      </article>)}
    </section>}
    {data.items && <details className="v2-card secrets-sets"><summary>Наборы секретов{Object.keys(sets).length ? `: ${Object.keys(sets).length}` : ""}</summary>
      <p className="v2-muted">Набор нужен, если разным подключениям положены разные секреты. Выдать набор можно в карточке <a href="#clients">подключения</a>, один секрет может входить в несколько.</p>
      <form className="secrets-new-set" onSubmit={(event) => {
        event.preventDefault(); const input = event.currentTarget.querySelector("input")!, name = input.value.trim();
        void run("create_set", { name, confirm: true }, `Набор «${name}» создан.`); input.value = "";
      }}><label>Новый набор<input required maxLength={100} placeholder="Например, Бухгалтерия" /></label><button className="v2-button" disabled={busy}>Создать набор</button></form>
      <ul>{Object.entries(sets).map(([id, name]) => <li key={id}><span>{name}</span><button className="v2-text-button v2-danger" type="button" disabled={busy} onClick={() => setRemoving({ title: `Удалить набор «${name}»?`, text: "Подключения с этим набором потеряют доступ к его секретам. Сами секреты останутся.", action: "delete_set", fields: { secret_set: id, confirm: true }, done: `Набор «${name}» удалён.` })}>Удалить набор</button></li>)}</ul>
    </details>}
    {form && <SecretForm mode={form} sets={sets} busy={busy} error={error} onClose={() => setForm(null)} onSubmit={(action, fields) => void run(action, fields, action === "add" ? `Секрет «${fields.name}» сохранён.` : action === "update" ? "Изменения сохранены." : "Новое значение сохранено.")} />}
    {revealed && <SecretReveal reference={revealed.secret_ref} name={titleOf(revealed)} onClose={closeReveal} />}
    {removing && <V2Dialog title={removing.title} busy={busy} onClose={() => setRemoving(null)}><p>{removing.text}</p><div className="v2-dialog-actions"><button className="v2-button" type="button" disabled={busy} onClick={() => setRemoving(null)}>Отмена</button><button className="v2-button v2-danger" type="button" disabled={busy} onClick={() => void run(removing.action, removing.fields, removing.done)}>Да, удалить</button></div></V2Dialog>}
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
  }}><summary>Когда им пользовались</summary>
    {error ? <p role="alert">История не прочиталась</p> : history && <>
      <p>{history.last_use ? `Последний раз: ${when(history.last_use)}.` : `С ${when(history.tracking_since)} обращений не записано.`}</p>
      {history.coverage === "incomplete" && <p className="v2-muted">История неполная: некоторые обращения могли не записаться.</p>}
      {history.events.length > 0 && <ul>{history.events.map((row, index) => <li key={index}>{when(row.time)} · {row.method === "environment" ? "в команду" : row.method} · подключение {row.actor} · {row.outcome === "completed" ? "готово" : row.outcome}</li>)}</ul>}
      {history.events.length > 0 && <p className="v2-muted">Подключения и команды здесь показаны отпечатками, а не именами.</p>}
    </>}
  </details>;
}
