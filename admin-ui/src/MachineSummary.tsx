import { locale, t } from "./i18n";
import { useState, type FormEvent } from "react";
import { putMachineDisplay, type MachineDisplayAction } from "./api";
import { machineStatusLabel, type Machine } from "./machineData";
import type { PhysicalMachine } from "./physicalMachines";
import { ago, exactTime } from "./when";
import { plural } from "./ui/format";

/** "full" is a hub with a client in one program; everything else on a machine is a client alone. */
const roleOf = (machine: Machine) => machine.nodeCount ? t("machineSummary.full") : t("machineSummary.standalone-client");

function advice(machine: Machine): string {
  if (machine.status === "online") return "";
  if (machine.status === "awaiting_approval") return t("machineSummary.the-client-is-requesting-a");
  if (["offline", "stale"].includes(machine.status)) return t("machineSummary.the-machine-stopped-responding-it");
  return "";
}

export default function MachineSummary({ machine, group, machines, revision, versions, onSelect, onSaved }: {
  machine: Machine; group: PhysicalMachine; machines: readonly Machine[]; revision?: number; versions: { hub: string; shell: string }; onSelect: (id: string) => void; onSaved: () => void;
}) {
  const [draft, setDraft] = useState<string | null>(null);
  const [peer, setPeer] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const editable = revision !== undefined && machine.identityVerified && machine.primaryAvailable;
  const others = machines.filter((item) => item.id !== machine.id && item.identityVerified && item.primaryAvailable && !group.instances.includes(item)
    && !(item.physicalId && machine.physicalId));
  const alike = others.filter((item) => item.computerHint && item.computerHint === machine.computerHint);

  async function save(action: MachineDisplayAction, done: string) {
    setBusy(true); setError(""); setNotice("");
    try { await putMachineDisplay(revision!, machine.id, action); setDraft(null); setPeer(""); setNotice(done); onSaved(); }
    catch (reason) { setError(reason instanceof Error ? reason.message : t("machineSummary.not-saved-try-again")); }
    finally { setBusy(false); }
  }
  const join = (item: Machine) => void save({ action: "associate", peer_machine_id: item.id, confirmed: true }, t("machineSummary.these-entries-now-appear-as"));

  return <section className="v2-card v2-machine-summary" aria-label={t("machineSummary.about-this-machine")}>
    <div className="v2-machine-title">
      <div><h2>{group.name}</h2>
        <p className={machine.status === "online" ? "is-online" : "v2-muted"}><span className={`v2-machine-dot is-${machine.status === "online" ? "online" : "offline"}`} aria-hidden="true" /> {machineStatusLabel(machine.status)}{machine.status !== "online" && machine.lastSeen ? <>{t("machineSummary.last-responded") + " "}<time title={exactTime(machine.lastSeen * 1000)}>{ago(machine.lastSeen * 1000)}, {exactTime(machine.lastSeen * 1000)}</time></> : null}</p></div>
      {editable && draft === null && <button type="button" className="v2-button" disabled={busy} onClick={() => { setNotice(""); setDraft(machine.displayAlias ?? ""); }}>{t("machineSummary.rename")}</button>}
    </div>
    {draft !== null && <form className="v2-inline-form" onSubmit={(event: FormEvent) => { event.preventDefault(); void save({ action: "rename", alias: draft.trim() }, t("machineSummary.name-saved")); }}>
      <label>{t("machineSummary.machine-name")}<input autoFocus maxLength={80} value={draft} placeholder={machine.reportedName} onChange={(event) => setDraft(event.target.value)} disabled={busy} /></label>
      <button type="submit" className="v2-button v2-primary" disabled={busy || draft.trim() === (machine.displayAlias ?? "")}>{t("machineSummary.save")}</button>
      <button type="button" className="v2-button" disabled={busy} onClick={() => setDraft(null)}>{t("machineSummary.cancel")}</button>
      <p className="v2-muted">{t("machineSummary.only-you-see-this-name")}</p>
    </form>}
    {notice && <p className="v2-success" role="status">{notice}</p>}
    {error && <p className="v2-error" role="alert">{error}</p>}
    {machine.status !== "online" && (advice(machine) || machine.statusReason) && <p className="v2-notice">{advice(machine) || machine.statusReason}</p>}
    {machine.primaryAvailable === false && <p className="v2-notice">{t("machineSummary.this-is-an-old-entry")}</p>}
    {group.instances.length > 1 && <div className="v2-machine-clients"><h3>{t("machineSummary.on-this-computer") + " "}{plural(group.instances.length, t("machineSummary.application"), t("machineSummary.applications"), t("machineSummary.applications-2"))} BezHands</h3>
      <p className="v2-muted">{t("machineSummary.each-has-its-own-access")}</p>
      <div>{group.instances.map((item) => <button key={item.id} type="button" aria-pressed={item.id === machine.id} onClick={() => onSelect(item.id)}><strong>{item.reportedName ?? item.name}</strong><small>{roleOf(item)} · {machineStatusLabel(item.status).toLocaleLowerCase(locale())}</small></button>)}</div></div>}
    {editable && alike.map((item) => <p className="v2-notice" key={item.id}>{t("machineSummary.another-bezhands-application-on-this")}{item.name}», {roleOf(item)}{t("machineSummary.this-entry") + " "}{roleOf(machine)}. <button className="v2-text-button" type="button" disabled={busy} onClick={() => join(item)}>{t("machineSummary.show-as-one-machine")}</button></p>)}
    <details className="v2-machine-technical"><summary>{t("machineSummary.technical-data")}</summary>
      <dl className="v2-facts">
        <div><dt>{t("machineSummary.name-for-agents")}</dt><dd><code>{machine.primaryTarget ?? machine.id}</code></dd></div>
        {machine.hostname && <div><dt>{t("machineSummary.computer-name")}</dt><dd><code>{machine.hostname}</code></dd></div>}
        <div><dt>{t("machineSummary.installed-components")}</dt><dd>{roleOf(machine)}</dd></div>
        <div><dt>{t("machineSummary.versions")}</dt><dd>{[machine.nodeCount ? versions.hub : "", versions.shell].filter(Boolean).join(", ")}</dd></div>
        <div><dt>{t("machineSummary.key")}</dt><dd>{machine.identityVerified ? t("machineSummary.verified") : t("machineSummary.not-verified-this-entry-may")}</dd></div>
        {(machine.aliases?.length ?? 0) > 1 && <div><dt>{t("machineSummary.previous-names")}</dt><dd>{machine.aliases!.filter((name) => name !== machine.primaryTarget).map((name) => <code key={name}>{name} </code>)}</dd></div>}
      </dl>
      {editable && others.length > 0 && <div className="v2-inline-form"><label>{t("machineSummary.this-is-the-same-computer")}<select value={peer} disabled={busy} onChange={(event) => setPeer(event.target.value)}><option value="">{t("machineSummary.not-selected")}</option>{others.map((item) => <option key={item.id} value={item.id}>{item.name}</option>)}</select></label>
        <button type="button" className="v2-button" disabled={busy || !peer} onClick={() => join(others.find((item) => item.id === peer)!)}>{t("machineSummary.show-together")}</button>
        <p className="v2-muted">{t("machineSummary.this-only-changes-how-the")}</p></div>}
      {editable && machine.physicalSource === "owner_confirmed" && <button type="button" className="v2-text-button" disabled={busy} onClick={() => void save({ action: "disassociate", confirmed: true }, t("machineSummary.the-entries-now-appear-separately"))}>{t("machineSummary.show-entries-separately")}</button>}
    </details>
  </section>;
}
