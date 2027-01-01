import { t } from "./i18n";
import { useEffect, useState } from "react";
import { getMachinesOverview } from "./api";
import { parseMachineOverview, type Machine, type MachineMcp } from "./machineData";

type Slots = Record<string, Record<string, string>>;
const slots = [
  { key: "browser_use", labelKey: "provider.browser", providers: ["bezbrowser"] },
  { key: "computer_use", labelKey: "provider.screen-control", providers: ["agent-desktop", "agent-device"] },
  { key: "secrets", labelKey: "nav.secrets", providers: ["builtin", "edge-autofill", "windows-credential-manager", "windows-hello"] },
  { key: "memory", labelKey: "provider.memory", providers: ["GrepMesh"] },
  { key: "publish", labelKey: "provider.publishing", providers: ["bezhook", "cloudflared", "ngrok"] },
] as const;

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
    if (ref === "builtin") return t("provider.builtin");
    const matches = registered.filter(item => item.ref === ref && (scope === "defaults" || item.parentId === scope));
    if (!matches.length) return t("provider.not-found");
    if (matches.some(item => item.registered && item.status === "online")) return t("provider.online");
    return matches.some(item => item.registered) ? t("provider.offline") : t("provider.not-connected");
  };
  return <section className="card auth-card"><h2>{t("provider.heading")}</h2>
    <p className="v2-muted">{t("provider.description")} <a href="#clients">{t("provider.access-link")}</a></p>
    <label>{t("provider.scope")} <select value={scope} onChange={event => setScope(event.target.value)}><option value="defaults">{t("provider.all")}</option>{machines.filter(machine => machine.primaryTarget).map(machine => <option key={machine.id} value={machine.primaryTarget}>{machine.name}</option>)}</select></label>
    {inventoryError && <p>{t("provider.inventory-error")}</p>}
    {slots.map(slot => {
      const current = group[slot.key] || (scope === "defaults" ? ({ browser_use: "bezbrowser", computer_use: "agent-desktop", secrets: "builtin", memory: "disabled", publish: "bezhook" } as Record<string, string>)[slot.key] : "inherit");
      const label = t(slot.labelKey);
      const choices = [...slot.providers, ...(slot.key === "memory" && ![...slot.providers, "disabled", "inherit"].includes(current) ? [current] : [])];
      return <div className="client-row" key={slot.key}><strong>{label}</strong><label><span className="v2-visually-hidden">{t("provider.choice-label", { slot: label })}</span><select aria-label={t("provider.choice-label", { slot: label })} value={current} disabled={disabled} onChange={event => update(slot.key, event.target.value)}>
        {scope !== "defaults" && <option value="inherit">{t("provider.inherit")}</option>}<option value="disabled">{t("provider.disabled")}</option>{choices.map(choice => <option key={choice} value={choice}>{choice}</option>)}
      </select></label>{slot.key === "memory" && <label>{t("provider.other-memory")} <input aria-label={t("provider.other-memory")} disabled={disabled} placeholder={t("provider.mcp-name")} onBlur={event => { if (event.target.value.trim()) update(slot.key, event.target.value.trim()); }} /></label>}<span>{current === "disabled" ? t("provider.disabled") : current === "inherit" ? t("provider.from-default") : status(current)}</span></div>;
    })}
  </section>;
}
