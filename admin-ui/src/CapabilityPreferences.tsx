import { useEffect, useState } from "react";
import { getMachinesOverview } from "./api";
import { parseMachineOverview, type Machine, type MachineMcp } from "./machineData";

type Slots = Record<string, Record<string, string>>;
const slots = [
  { key: "browser_use", name: "Браузер", providers: ["bezbrowser"] },
  { key: "computer_use", name: "Управление экраном", providers: ["nova", "agent-desktop"] },
  { key: "secrets", name: "Секреты", providers: ["builtin", "edge-autofill", "windows-credential-manager", "windows-hello"] },
  { key: "memory", name: "Память", providers: ["GrepMesh"] },
  { key: "publish", name: "Публикация ссылок", providers: ["bezhook", "cloudflared", "ngrok"] },
];

export default function CapabilityPreferences({ value, onChange, disabled }: { value: unknown; onChange: (value: Slots) => void; disabled: boolean }) {
  const [scope, setScope] = useState("defaults");
  const [machines, setMachines] = useState<Machine[]>([]);
  const [registered, setRegistered] = useState<MachineMcp[]>([]);
  const [inventoryError, setInventoryError] = useState(false);
  useEffect(() => {
    const controller = new AbortController();
    getMachinesOverview(controller.signal).then(result => { const inventory = parseMachineOverview(result); setMachines(inventory.machines); setRegistered(inventory.registered); }).catch(() => { if (!controller.signal.aborted) setInventoryError(true); });
    return () => controller.abort();
  }, []);
  const settings = value && typeof value === "object" && !Array.isArray(value) ? value as Slots : {};
  const group = settings[scope] || {};
  const update = (key: string, choice: string) => onChange({ ...settings, [scope]: { ...group, [key]: choice } });
  const status = (ref: string) => {
    if (ref === "builtin") return "Встроено в хаб";
    const matches = registered.filter(item => item.ref === ref && (scope === "defaults" || item.parentId === scope));
    if (!matches.length) return "На машинах не найдена";
    if (matches.some(item => item.registered && item.status === "online")) return "Подключена и на связи";
    return matches.some(item => item.registered) ? "Подключена, но сейчас не на связи" : "Настроена, но ещё не подключалась";
  };
  return <section className="card auth-card"><h2>Чем пользуются агенты</h2>
    <p className="v2-muted">Какую программу агент возьмёт, когда ему понадобится браузер, экран, пароль или память. Прав это не добавляет: их задают в <a href="#clients">подключениях</a>.</p>
    <label>Для каких машин <select value={scope} onChange={event => setScope(event.target.value)}><option value="defaults">Для всех</option>{machines.filter(machine => machine.primaryTarget).map(machine => <option key={machine.id} value={machine.primaryTarget}>{machine.name}</option>)}</select></label>
    {inventoryError && <p>Список машин сейчас не прочитан, можно менять только общий выбор.</p>}
    {slots.map(slot => {
      const current = group[slot.key] || (scope === "defaults" ? ({ browser_use: "bezbrowser", computer_use: "", secrets: "builtin", memory: "disabled", publish: "bezhook" } as Record<string, string>)[slot.key] : "inherit");
      const choices = [...slot.providers, ...(slot.key === "memory" && ![...slot.providers, "disabled", "inherit"].includes(current) ? [current] : [])];
      return <div className="client-row" key={slot.key}><strong>{slot.name}</strong><label><span className="v2-visually-hidden">{slot.name}: программа</span><select aria-label={`${slot.name}: программа`} value={current} disabled={disabled} onChange={event => update(slot.key, event.target.value)}>
        {current === "" && <option value="">Nova, где она есть, иначе agent-desktop</option>}{scope !== "defaults" && <option value="inherit">Как у всех</option>}<option value="disabled">Выключено</option>{choices.map(choice => <option key={choice} value={choice}>{choice}</option>)}
      </select></label>{slot.key === "memory" && <label>Другой MCP для памяти <input aria-label="Другой MCP для памяти" disabled={disabled} placeholder="Имя MCP" onBlur={event => { if (event.target.value.trim()) update(slot.key, event.target.value.trim()); }} /></label>}<span>{current === "disabled" ? "Выключено" : current === "inherit" ? "Выбор берётся из общего" : current === "" ? "Хаб выбирает сам" : status(current)}</span></div>;
    })}
  </section>;
}
