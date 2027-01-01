import { t } from "./i18n";
import { useState, type FormEvent } from "react";
import V2Dialog from "./V2Dialog";
import type { SecretItem, VaultFields } from "./vault";

export type SecretFormMode = { kind: "add" } | { kind: "update" | "replace"; item: SecretItem };
type Audience = "shared" | "sets" | "decoy";

const titles = { add: "secretForm.new", update: "secretForm.name-and-access", replace: "secretForm.replace-value" } as const;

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

  return <V2Dialog title={item && !describes ? `${t(titles[mode.kind])}: ${item.name || item.label}` : t(titles[mode.kind])} busy={busy} onClose={onClose}>
    <form className="v2-form" autoComplete="off" onSubmit={submit}>
      {error && <p className="v2-error" role="alert">{error}</p>}
      {describes && <label>{t("secretForm.name")}<input name="name" required defaultValue={item?.name} placeholder={t("secretForm.name-example")} /></label>}
      {mode.kind !== "update" && <label>{t("secretForm.value")}<input name="value" type={visible ? "text" : "password"} autoComplete="new-password" spellCheck={false} required /></label>}
      {mode.kind !== "update" && <label className="v2-check"><input type="checkbox" checked={visible} onChange={(event) => setVisible(event.target.checked)} />{t("secretForm.show-input")}</label>}
      {mode.kind === "replace" && <p className="v2-muted">{t("secretForm.replace-warning")}</p>}
      {describes && <>
        <label>{t("secretForm.site-or-app")}<input name="scope" defaultValue={item?.scope?.join(", ")} placeholder={t("secretForm.scope-hint")} /></label>
        <label>{t("secretForm.account")}<input name="account" defaultValue={item?.account} placeholder={t("secretForm.account-hint")} /></label>
        <fieldset><legend>{t("secretForm.audience")}</legend>
          {choice("shared", t("secretForm.shared"), t("secretForm.shared-hint"))}
          {Object.keys(sets).length > 0 && choice("sets", t("secretForm.selected-sets"), t("secretForm.sets-hint"))}
          {audience === "sets" && <div className="v2-choice-list">{Object.entries(sets).map(([id, name]) => <label className="v2-check" key={id}><input type="checkbox" checked={chosen.includes(id)} onChange={() => setChosen((ids) => ids.includes(id) ? ids.filter((value) => value !== id) : [...ids, id])} />{name}</label>)}</div>}
          {mode.kind === "add" && <details><summary>{t("secretForm.make-decoy")}</summary>{choice("decoy", t("secretForm.decoy"), t("secretForm.decoy-hint"))}</details>}
        </fieldset>
      </>}
      <div className="v2-dialog-actions"><button className="v2-button" type="button" disabled={busy} onClick={onClose}>{t("secretForm.cancel")}</button><button className="v2-button v2-primary" disabled={busy || describes && audience === "sets" && !chosen.length}>{busy ? t("secretForm.saving") : t("secretForm.save")}</button></div>
    </form>
  </V2Dialog>;
}
