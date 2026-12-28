import { useState, type FormEvent } from "react";
import { putMachineDisplay, type MachineDisplayAction } from "./api";
import { machineStatusLabel, type Machine } from "./machineData";
import type { PhysicalMachine } from "./physicalMachines";
import { ago, exactTime } from "./when";
import { plural } from "./ui/format";

/** "full" is a hub with a client in one program; everything else on a machine is a client alone. */
const roleOf = (machine: Machine) => machine.nodeCount ? "хаб с клиентом" : "отдельный клиент";

function advice(machine: Machine): string {
  if (machine.status === "online") return "";
  if (machine.status === "awaiting_approval") return "Клиент просит подключить его. Одобрите его в «Безопасности», если это ваша машина.";
  if (["offline", "stale"].includes(machine.status)) return "Машина перестала выходить на связь: выключена, уснула, потеряла интернет или на ней остановлен клиент. Причину хаб не знает, в журнале её тоже нет: проверить можно только на самой машине. Когда клиент снова выйдет на связь, она вернётся сама.";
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
    catch (reason) { setError(reason instanceof Error ? reason.message : "Не сохранилось. Попробуйте ещё раз."); }
    finally { setBusy(false); }
  }
  const join = (item: Machine) => void save({ action: "associate", peer_machine_id: item.id, confirmed: true }, "Теперь это одна машина.");

  return <section className="v2-card v2-machine-summary" aria-label="О машине">
    <div className="v2-machine-title">
      <div><h2>{group.name}</h2>
        <p className={machine.status === "online" ? "is-online" : "v2-muted"}><span className={`v2-machine-dot is-${machine.status === "online" ? "online" : "offline"}`} aria-hidden="true" /> {machineStatusLabel(machine.status)}{machine.status !== "online" && machine.lastSeen ? <>, последний раз отвечала <time title={exactTime(machine.lastSeen * 1000)}>{ago(machine.lastSeen * 1000)}, {exactTime(machine.lastSeen * 1000)}</time></> : null}</p></div>
      {editable && draft === null && <button type="button" className="v2-button" disabled={busy} onClick={() => { setNotice(""); setDraft(machine.displayAlias ?? ""); }}>Переименовать</button>}
    </div>
    {draft !== null && <form className="v2-inline-form" onSubmit={(event: FormEvent) => { event.preventDefault(); void save({ action: "rename", alias: draft.trim() }, "Название сохранено."); }}>
      <label>Название машины<input autoFocus maxLength={80} value={draft} placeholder={machine.reportedName} onChange={(event) => setDraft(event.target.value)} disabled={busy} /></label>
      <button type="submit" className="v2-button v2-primary" disabled={busy || draft.trim() === (machine.displayAlias ?? "")}>Сохранить</button>
      <button type="button" className="v2-button" disabled={busy} onClick={() => setDraft(null)}>Отмена</button>
      <p className="v2-muted">Название видите только вы. Агенты находят машину по прежнему имени. Пустое поле вернёт его.</p>
    </form>}
    {notice && <p className="v2-success" role="status">{notice}</p>}
    {error && <p className="v2-error" role="alert">{error}</p>}
    {machine.status !== "online" && (advice(machine) || machine.statusReason) && <p className="v2-notice">{advice(machine) || machine.statusReason}</p>}
    {machine.primaryAvailable === false && <p className="v2-notice">Старая запись. Под этим именем теперь работает другая машина, поэтому действия здесь закрыты.</p>}
    {group.instances.length > 1 && <div className="v2-machine-clients"><h3>На этом компьютере {plural(group.instances.length, "программа", "программы", "программ")} BezHands</h3>
      <p className="v2-muted">У каждой свои права и свои MCP. Выберите, какую показать.</p>
      <div>{group.instances.map((item) => <button key={item.id} type="button" aria-pressed={item.id === machine.id} onClick={() => onSelect(item.id)}><strong>{item.reportedName ?? item.name}</strong><small>{roleOf(item)} · {machineStatusLabel(item.status).toLocaleLowerCase("ru-RU")}</small></button>)}</div></div>}
    {editable && alike.map((item) => <p className="v2-notice" key={item.id}>На этом же компьютере стоит ещё одна программа BezHands: «{item.name}», {roleOf(item)}. А эта запись: {roleOf(machine)}. <button className="v2-text-button" type="button" disabled={busy} onClick={() => join(item)}>Показывать как одну машину</button></p>)}
    <details className="v2-machine-technical"><summary>Технические данные</summary>
      <dl className="v2-facts">
        <div><dt>Имя для агентов</dt><dd><code>{machine.primaryTarget ?? machine.id}</code></dd></div>
        {machine.hostname && <div><dt>Имя компьютера</dt><dd><code>{machine.hostname}</code></dd></div>}
        <div><dt>Что установлено</dt><dd>{roleOf(machine)}</dd></div>
        <div><dt>Версии</dt><dd>{[machine.nodeCount ? versions.hub : "", versions.shell].filter(Boolean).join(", ")}</dd></div>
        <div><dt>Ключ</dt><dd>{machine.identityVerified ? "проверен" : "не проверен, запись может быть устаревшей"}</dd></div>
        {(machine.aliases?.length ?? 0) > 1 && <div><dt>Прежние имена</dt><dd>{machine.aliases!.filter((name) => name !== machine.primaryTarget).map((name) => <code key={name}>{name} </code>)}</dd></div>}
      </dl>
      {editable && others.length > 0 && <div className="v2-inline-form"><label>Это тот же компьютер, что и<select value={peer} disabled={busy} onChange={(event) => setPeer(event.target.value)}><option value="">не выбрано</option>{others.map((item) => <option key={item.id} value={item.id}>{item.name}</option>)}</select></label>
        <button type="button" className="v2-button" disabled={busy || !peer} onClick={() => join(others.find((item) => item.id === peer)!)}>Показывать вместе</button>
        <p className="v2-muted">Меняется только вид списка. Права, задачи и программы останутся как есть.</p></div>}
      {editable && machine.physicalSource === "owner_confirmed" && <button type="button" className="v2-text-button" disabled={busy} onClick={() => void save({ action: "disassociate", confirmed: true }, "Записи снова показаны отдельно.")}>Показывать записи отдельно</button>}
    </details>
  </section>;
}
