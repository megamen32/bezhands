import { useState, type FormEvent } from "react";
import V2Dialog from "./V2Dialog";
import type { SecretItem, VaultFields } from "./vault";

export type SecretFormMode = { kind: "add" } | { kind: "update" | "replace"; item: SecretItem };
type Audience = "shared" | "sets" | "decoy";

const titles = { add: "Новый секрет", update: "Имя и доступ", replace: "Новое значение" };

export default function SecretForm({ mode, sets, busy, error, onClose, onSubmit }: {
  mode: SecretFormMode; sets: Record<string, string>; busy: boolean; error: string; onClose: () => void; onSubmit: (action: string, fields: VaultFields) => void;
}) {
  const item = mode.kind === "add" ? undefined : mode.item;
  const [audience, setAudience] = useState<Audience>(item?.visibility === "sets" ? "sets" : "shared");
  const [chosen, setChosen] = useState<string[]>(item?.sets ?? []);
  const [visible, setVisible] = useState(false);
  const describes = mode.kind !== "replace";
  const choice = (value: Audience, label: string, hint: string) => <label className="v2-choice"><input type="radio" name="audience" checked={audience === value} onChange={() => setAudience(value)} /><span>{label}<small>{hint}</small></span></label>;

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const data = new FormData(event.currentTarget), text = (key: string) => String(data.get(key) ?? "");
    onSubmit(mode.kind, {
      ...(item ? { ref: item.secret_ref } : {}),
      ...(describes ? { name: text("name").trim(), scope: text("scope"), account: text("account").trim(), visibility: audience, ...(audience === "sets" ? { sets: chosen } : {}) } : {}),
      ...(mode.kind === "update" ? {} : { value: text("value") }), confirm: true,
    });
  }

  return <V2Dialog title={item && !describes ? `${titles[mode.kind]}: ${item.name || item.label}` : titles[mode.kind]} busy={busy} onClose={onClose}>
    <form className="v2-form" autoComplete="off" onSubmit={submit}>
      {error && <p className="v2-error" role="alert">{error}</p>}
      {describes && <label>Имя<input name="name" required defaultValue={item?.name} placeholder="Например, github-token" /></label>}
      {mode.kind !== "update" && <label>Значение<input name="value" type={visible ? "text" : "password"} autoComplete="new-password" spellCheck={false} required /></label>}
      {mode.kind !== "update" && <label className="v2-check"><input type="checkbox" checked={visible} onChange={(event) => setVisible(event.target.checked)} />Показывать, что ввожу</label>}
      {mode.kind === "replace" && <p className="v2-muted">Прежнее значение удалится. Агенты возьмут новое по тому же имени, а прежняя ссылка на секрет перестанет работать.</p>}
      {describes && <>
        <label>Сайт или приложение<input name="scope" defaultValue={item?.scope?.join(", ")} placeholder="Необязательно, несколько через запятую" /></label>
        <label>Аккаунт<input name="account" defaultValue={item?.account} placeholder="Необязательно, логин или почта" /></label>
        <fieldset><legend>Кому доступен</legend>
          {choice("shared", "Всем подключениям, которым разрешены секреты", "Обычный выбор.")}
          {Object.keys(sets).length > 0 && choice("sets", "Только выбранным наборам", "Его получат подключения, которым выдан такой набор.")}
          {audience === "sets" && <div className="v2-choice-list">{Object.entries(sets).map(([id, name]) => <label className="v2-check" key={id}><input type="checkbox" checked={chosen.includes(id)} onChange={() => setChosen((ids) => ids.includes(id) ? ids.filter((value) => value !== id) : [...ids, id])} />{name}</label>)}</div>}
          {mode.kind === "add" && <details><summary>Сделать приманкой</summary>{choice("decoy", "Приманка", "Выдуманный пароль, который выглядит как настоящий. Если его кто-то прочитает, в журнале появится запись.")}</details>}
        </fieldset>
      </>}
      <div className="v2-dialog-actions"><button className="v2-button" type="button" disabled={busy} onClick={onClose}>Отмена</button><button className="v2-button v2-primary" disabled={busy || describes && audience === "sets" && !chosen.length}>{busy ? "Сохраняю…" : "Сохранить"}</button></div>
    </form>
  </V2Dialog>;
}
