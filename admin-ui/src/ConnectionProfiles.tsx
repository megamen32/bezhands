import { t } from "./i18n";
import { useEffect, useState } from "react";
import { listInstructionIds } from "./api";
import { vault } from "./vault";

type Binding = { secret_set: string; instruction_set: string; binding_revision: number; sets?: Record<string, string> };

export default function ConnectionProfiles({ id, disabled, onSaved }: { id: string; disabled: boolean; onSaved: () => void }) {
  const [binding, setBinding] = useState<Binding>();
  const [instructions, setInstructions] = useState<string[]>([]);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    let active = true;
    Promise.all([vault<Binding>("binding", { connection_id: id }), listInstructionIds()]).then(([value, ids]) => {
      if (active) { setBinding(value); setInstructions([...new Set(["default", ...ids])]); }
    }).catch(() => { if (active) setError(t("connectionProfiles.secret-and-instruction-settings-are")); });
    return () => { active = false; };
  }, [id]);

  return <section className="v2-card"><h3>{t("connectionProfiles.secrets-and-instructions")}</h3>
    {error && <p className="v2-error">{error}</p>}
    {binding && <form className="v2-form" onSubmit={async event => {
      event.preventDefault();
      const form = event.currentTarget;
      const secret = form.querySelector<HTMLSelectElement>("[name=secret_set]")!;
      const instruction = form.querySelector<HTMLSelectElement>("[name=instruction_set]")!;
      if (!window.confirm(t("connectionProfiles.secrets-instructions-save", { v0: secret.selectedOptions[0].text, v1: instruction.value }))) return;
      setBusy(true); setError("");
      try {
        await vault("bind", { connection_id: id, binding_revision: binding.binding_revision, secret_set: secret.value, instruction_set: instruction.value, confirm: true });
        onSaved();
      } catch { setError(t("connectionProfiles.changes-were-not-saved-refresh")); }
      finally { setBusy(false); }
    }}>
      <label>{t("connectionProfiles.secret-set")}<select name="secret_set" defaultValue={binding.secret_set} disabled={disabled || busy}>
        {!binding.secret_set && <option value="">{t("connectionProfiles.keep-the-existing-setting")}</option>}
        {binding.secret_set.startsWith("set-") && !binding.sets?.[binding.secret_set] && <option value={binding.secret_set} disabled>{t("connectionProfiles.the-set-was-deleted-access")}</option>}
        <option value="none">{t("connectionProfiles.no-access")}</option><option value="shared">{t("connectionProfiles.shared-only")}</option>
        {Object.entries(binding.sets ?? {}).map(([key, name]) => <option key={key} value={key}>{name}{" " + t("connectionProfiles.shared")}</option>)}
        <option value="owner">{t("connectionProfiles.all-current-and-future-secrets")}</option>
      </select></label>
      <label>{t("connectionProfiles.instructions-for-the-agent")}<select name="instruction_set" defaultValue={binding.instruction_set} disabled={disabled || busy}>
        {instructions.map(key => <option key={key} value={key}>{key}</option>)}
      </select></label>
      <p className="v2-muted">{t("connectionProfiles.choose-which-secrets-are-available") + " "}<a href="#secrets">{t("connectionProfiles.secret-sets")}</a></p>
      <button className="v2-button" disabled={disabled || busy}>{t("connectionProfiles.save-secrets-and-instructions")}</button>
    </form>}
  </section>;
}
