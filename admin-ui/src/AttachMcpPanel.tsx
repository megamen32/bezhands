import { t } from "./i18n";
import { useEffect, useRef, useState } from "react";
import { adminMcpAttachRequest as manage, type McpAttachMachine } from "./api";
import { McpToolList, type McpTool } from "./McpTools";
import { friendlyServerName, serverStatusLabel } from "./ui/format";

const letters: Record<string, string> = { а: "a", б: "b", в: "v", г: "g", д: "d", е: "e", ё: "e", ж: "zh", з: "z", и: "i", й: "y", к: "k", л: "l", м: "m", н: "n", о: "o", п: "p", р: "r", с: "s", т: "t", у: "u", ф: "f", х: "h", ц: "c", ч: "ch", ш: "sh", щ: "sch", ы: "y", э: "e", ю: "yu", я: "ya" };
/** Agents call an MCP by a short Latin name, made here from the one a person typed. */
const shortName = (name: string) => [...name.toLowerCase()].map((char) => letters[char] ?? char).join("").replace(/[^a-z0-9._-]+/g, "-").replace(/^[^a-z0-9]+|-+$/g, "").slice(0, 64);

type Header = { id: number; name: string; value: string; sensitive: boolean };
type Argument = { id: number; value: string };
type Auth = "none" | "bearer" | "oauth";
type Outcome = { target: string; ref: string; state: "applied" | "waiting" | "failed"; health: string; auth: Auth; saved?: boolean; link?: string; note?: string; warning?: string; tools?: McpTool[] };
type Inventory = { response: { servers: { ref: string; health?: { protocol?: { state?: string } } }[] } };

const protectedName = /authorization|cookie|token|key|secret|password|passwd|credential|signature/i;
const reservedName = /^(mcp-|proxy-|sec-|x-forwarded-)|^(accept|accept-encoding|content-type|content-length|content-encoding|connection|host|transfer-encoding|trailer|te|upgrade|keep-alive|origin|forwarded|last-event-id|user-agent|expect)$/i;
const sensitive = (header: Header) => header.sensitive || protectedName.test(header.name);
const machineName = (machine: McpAttachMachine) => friendlyServerName(machine.target, machine.name);
const byteLength = (value: string) => new TextEncoder().encode(value).length;
const healthLabel: Record<string, string> = { get ready() { return t("attach.responding"); }, get failed() { return t("attach.did-not-respond-to-the"); }, get auth_required() { return t("attach.requires-sign-in"); } };

function invalidHeaderValue(value: string) {
  return byteLength(value) > 2048 || [...value].some((character) => {
    const code = character.charCodeAt(0);
    return (code < 32 && code !== 9) || code === 127;
  });
}

function safeOAuthLink(value: string | undefined) {
  try {
    const url = new URL(value ?? "");
    if (["https:", "http:"].includes(url.protocol) && !url.username && !url.password) return url.href;
  } catch { /* malformed links are not rendered */ }
  return undefined;
}

async function oauthState(row: Outcome): Promise<Outcome> {
  const { response } = await manage<{ response: { state: string } }>({ action: "oauth_state", target: row.target, ref: row.ref });
  switch (response.state) {
    case "pending": return { ...row, state: "waiting", note: undefined };
    case "authorized": return { ...row, state: "applied", link: undefined, note: t("attach.oauth-authorized") };
    default: return { ...row, state: "failed", link: undefined, note: t("attach.oauth-authorization-did-not-finish") };
  }
}

export default function AttachMcpPanel({ current, initialSource = "url", onBusyChange }: { current: string | null; initialSource?: "url" | "stdio"; onBusyChange?: (busy: boolean) => void }) {
  const [machines, setMachines] = useState<McpAttachMachine[]>([]);
  const [targets, setTargets] = useState<string[]>([]);
  const [source, setSource] = useState<"url" | "stdio">(initialSource);
  const [auth, setAuth] = useState<Auth>("none");
  const [name, setName] = useState("");
  const [chosenRef, setRef] = useState<string | null>(null);
  const ref = chosenRef ?? shortName(name);
  const [url, setUrl] = useState("");
  const [sse, setSse] = useState(false);
  const [bearer, setBearer] = useState("");
  const [visible, setVisible] = useState(false);
  const [headers, setHeaders] = useState<Header[]>([]);
  const [command, setCommand] = useState("");
  const [args, setArgs] = useState<Argument[]>([]);
  const [results, setResults] = useState<Outcome[]>([]);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [review, setReview] = useState(false);
  const [error, setError] = useState("");
  const [machineError, setMachineError] = useState("");
  const rowId = useRef(0);
  const initialCurrent = useRef(current);

  useEffect(() => { onBusyChange?.(busy); }, [busy, onBusyChange]);

  const loadMachines = async (signal?: AbortSignal) => {
    setLoading(true);
    try {
      const { machines } = await manage<{ machines: McpAttachMachine[] }>({ action: "attach_targets" }, signal);
      setMachines(machines);
      setMachineError("");
      return machines;
    } catch {
      if (!signal?.aborted) setMachineError(t("attach.could-not-load-approved-machines"));
      return [];
    } finally {
      if (!signal?.aborted) setLoading(false);
    }
  };

  useEffect(() => {
    const controller = new AbortController();
    void loadMachines(controller.signal).then((list) => {
      if (controller.signal.aborted) return;
      const selected = list.find((machine) => machine.reachable && machine.target === initialCurrent.current)
        ?? list.find((machine) => machine.reachable && machine.local);
      if (selected) setTargets([selected.target]);
    });
    return () => controller.abort();
  }, []);

  const failed = results.filter((row) => row.state === "failed");
  const available = machines.filter((machine) => machine.reachable);
  const selected = available.filter((machine) => targets.includes(machine.target));
  const retryable = failed.filter((row) => available.some((machine) => machine.target === row.target));
  const submitted = results.length > 0;
  const done = submitted && results.every((row) => row.state === "applied" && row.health !== "failed");
  const canEdit = !submitted || failed.some((row) => !row.saved);
  const confirmation = submitted ? retryable.map((row) => machines.find((machine) => machine.target === row.target)!) : selected;

  useEffect(() => {
    if (busy || !results.some((row) => row.state === "waiting")) return;
    let active = true;
    const timer = window.setTimeout(async () => {
      const updated = await Promise.all(results.map(async (row) => {
        if (row.state !== "waiting") return row;
        try { return await oauthState(row); } catch { return row; }
      }));
      if (active) setResults(updated);
    }, 3500);
    return () => { active = false; window.clearTimeout(timer); };
  }, [busy, results]);

  const clearSecrets = () => {
    setVisible(false);
    setBearer("");
    setHeaders((rows) => rows.map((row) => sensitive(row) ? { ...row, value: "" } : row));
  };

  function validate() {
    if (!/^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$/.test(ref) || byteLength(name) > 128) return t("attach.use-up-to-64-characters");
    if (source === "stdio") {
      if (!command || command.trim() !== command || byteLength(command) > 512 || args.some(({ value }) => byteLength(value) > 2048)) return t("attach.enter-the-program-then-add");
      return "";
    }
    try {
      const endpoint = new URL(url);
      if (!/^https?:\/\//.test(url) || /[\s#]/.test(url) || byteLength(url) > 2048 || endpoint.username || endpoint.password || [...endpoint.searchParams.keys()].some((key) => protectedName.test(key))) return t("attach.enter-an-http-s-url");
    } catch { return t("attach.enter-a-valid-url"); }
    if (auth === "bearer" && (!/^[a-zA-Z0-9._~+/-]+=*$/.test(bearer) || bearer.length > 4096)) return t("attach.enter-a-valid-bearer-token");
    const names = new Set<string>();
    for (const header of headers) {
      const key = header.name.toLowerCase();
      if (!/^[!#$%&'*+.^_`|~0-9a-z-]{1,64}$/i.test(key) || names.has(key) || reservedName.test(key) || key === "authorization" && auth !== "none") return t("attach.use-unique-non-reserved-headers");
      if (invalidHeaderValue(header.value) || sensitive(header) && !header.value.trim()) return t("attach.header-values-must-not-contain");
      names.add(key);
    }
    return "";
  }

  function prepare(event: React.FormEvent) {
    event.preventDefault();
    if (!confirmation.length || busy) return;
    const validation = canEdit ? validate() : "";
    setError(validation);
    setVisible(false);
    if (!validation) setReview(true);
  }

  async function apply() {
    const chosen = submitted ? retryable : selected.map(({ target }): Outcome => ({ target, ref, auth: source === "url" ? auth : "none", state: "failed", health: "unchecked" }));
    const config = source === "stdio" ? { name, ref, command, args: args.map(({ value }) => value) }
      : { name, ref, url, auth, ...(auth === "bearer" ? { bearer } : {}), ...(sse ? { transport: "sse" } : {}), headers: headers.map(({ name, value, sensitive }) => ({ name, value, sensitive })) };
    setReview(false);
    setBusy(true);
    clearSecrets();
    await Promise.all(chosen.map(async (initial) => {
      let row = initial;
      try {
        if (!row.saved) {
          const { response } = await manage<{ response: { ref: string; protocol_health: string; warning?: string; tools?: McpTool[] } }>({ action: "upsert", target: row.target, ...config });
          if (response.ref !== row.ref) throw new Error(t("attach.the-connection-was-not-confirmed"));
          row = { ...row, saved: true, health: response.protocol_health, warning: response.warning, tools: response.tools };
        }
        if (row.auth === "oauth") {
          const { response } = await manage<{ response: { authorization_url?: string } }>({ action: "oauth_start", target: row.target, ref: row.ref });
          const link = safeOAuthLink(response.authorization_url);
          if (!link) throw new Error(t("attach.settings-saved-but-oauth-authorization"));
          row = { ...row, state: "waiting", link, note: undefined };
          try { row = await oauthState(row); } catch { /* refresh polls existing state */ }
        } else {
          row = { ...row, state: "applied", note: row.health === "failed" ? t("attach.saved-but-the-mcp-service") : undefined };
        }
      } catch (caught) {
        const status = (caught as Error)?.message;
        row = { ...row, state: "failed", note: row.saved ? t("attach.settings-saved-but-oauth-authorization")
          : status === "400" ? t("attach.the-server-rejected-the-settings")
          : status === "403" || status === "404" || status === "409" ? t("attach.this-machine-is-unavailable-for")
          : t("attach.the-connection-was-not-confirmed") };
      }
      setResults((rows) => [...rows.filter(({ target }) => target !== row.target), row]);
    }));
    setBusy(false);
  }

  async function refresh() {
    setBusy(true);
    await loadMachines();
    const updated = await Promise.all(results.map(async (row) => {
      try {
        const { response } = await manage<Inventory>({ action: "list", target: row.target });
        const saved = response.servers.find(({ ref }) => ref === row.ref);
        const health = saved?.health?.protocol?.state;
        const checked = { ...row, health: health && health !== "unknown" ? health : row.health };
        if (row.saved && !saved) return { ...checked, state: "failed" as const, saved: false, note: t("attach.the-server-was-not-found") };
      if (row.saved && row.auth === "oauth" && (row.link || row.state === "applied")) return await oauthState(checked);
        return checked;
      } catch { return { ...row, note: t("attach.could-not-read-the-status") }; }
    }));
    setResults(updated);
    setBusy(false);
  }

  return <section id="attach-mcp" className="card tool-native-card connect-agent-panel attach-mcp-panel" aria-labelledby="attach-mcp-title">
    <h2 id="attach-mcp-title">{done ? t("attach.done") : t("attach.connect-mcp")}</h2>
    {machineError && <p role="alert" className="warning-text">{machineError}</p>}
    {review ? <div>
      <p>{t("attach.connect-on-machines", { name, machines: confirmation.map(machineName).join(", ") })}</p>
      <p className="muted-help">{source === "stdio" ? <>{t("attach.the-client-will-run") + " "}<code>{command}</code>{args.length > 0 ? t("attach.on-the-machine-with-the") : ""}.</> : <>{t("attach.url") + " "}<code>{url}</code></>}</p>
      {/^(http:)/.test(url) && source === "url" && <p className="warning-text">{t("attach.http-does-not-encrypt-this")}</p>}
      <button type="button" className="button primary" onClick={() => void apply()}>{t("attach.confirm")}</button>{" "}
      <button type="button" className="button secondary" onClick={() => setReview(false)}>{t("attach.back")}</button>
    </div> : done ? null : <form onSubmit={prepare} autoComplete="off">
      <fieldset className="workspace-fieldset" disabled={busy || submitted}>
        <legend>{t("attach.machines")}</legend>
        {loading && <p role="status">{t("attach.checking-machines")}</p>}
        {!loading && machines.length === 0 && <p className="muted-help">{t("attach.no-approved-machines")}</p>}
        <div className="mcp-checks">{machines.map((machine) => <label key={machine.target}><input type="checkbox" disabled={!machine.reachable} checked={targets.includes(machine.target) && machine.reachable}
          onChange={({ target }) => setTargets((ids) => target.checked ? [...ids, machine.target] : ids.filter((id) => id !== machine.target))} /> {machineName(machine)} · {machine.reachable ? t("attach.available") : serverStatusLabel(machine.state)}</label>)}</div>
      </fieldset>
      {canEdit && <fieldset className="workspace-fieldset" disabled={busy}>
        <legend>{t("attach.service-details")}</legend>
        <div className="form-grid">
          <label>{t("attach.name")}<input value={name} onChange={(event) => setName(event.target.value)} maxLength={128} placeholder={t("attach.for-example-weather")} required /></label>
          <div><label>{t("attach.name-for-agents")}<input value={ref} disabled={submitted} onChange={(event) => setRef(event.target.value)} maxLength={64} aria-describedby="mcp-ref-help" required /></label><small id="mcp-ref-help" className="muted-help">{t("attach.agents-use-this-name-to")}</small></div>
          <label>{t("attach.source")}<select value={source} disabled={submitted} onChange={(event) => { setSource(event.target.value as typeof source); clearSecrets(); }}><option value="url">{t("attach.by-url")}</option><option value="stdio">{t("attach.program-on-a-machine")}</option></select></label>
          {source === "url" ? <>
            <label>URL<input value={url} onChange={(event) => setUrl(event.target.value)} maxLength={2048} required /></label>
            <label>{t("attach.authentication")}<select value={auth} disabled={submitted} onChange={(event) => { setAuth(event.target.value as Auth); setBearer(""); setVisible(false); }}><option value="none">{t("attach.none")}</option><option value="oauth">{t("attach.sign-in-on-the-website")}</option><option value="bearer">{t("attach.key-or-token")}</option></select></label>
            {auth === "bearer" && <div><label htmlFor="attach-mcp-bearer">{t("attach.bearer-token")}</label><div className="connect-actions"><input id="attach-mcp-bearer" type={visible ? "text" : "password"} value={bearer} autoComplete="new-password" spellCheck={false} onChange={(event) => setBearer(event.target.value)} maxLength={4096} />
              <button type="button" className="button secondary" aria-label={t("attach.show-bearer-token")} aria-pressed={visible} aria-controls="attach-mcp-bearer" onClick={() => setVisible(!visible)}><svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true"><path d="M2 12s4-7 10-7 10 7 10 7-4 7-10 7S2 12 2 12Z"/><circle cx="12" cy="12" r="3"/>{visible && <path d="m3 3 18 18"/>}</svg></button></div></div>}
          </> : <label>{t("attach.program")}<input placeholder={t("attach.command-or-file-path")} value={command} onChange={(event) => setCommand(event.target.value)} maxLength={512} required /></label>}
        </div>
        {source === "stdio" ? <>
          <p className="muted-help">{t("attach.if-you-were-given-a")}</p>
          {args.map((arg, index) => <div key={arg.id} className="connect-actions"><label>{t("attach.argument") + " "}{index + 1}<input value={arg.value} maxLength={2048} onChange={(event) => setArgs(args.map((row) => row.id === arg.id ? { ...row, value: event.target.value } : row))} /></label><button type="button" className="button secondary" aria-label={t("attach.remove-argument", { v0: index + 1 })} onClick={() => setArgs(args.filter((row) => row.id !== arg.id))}>{t("attach.remove")}</button></div>)}
          <button type="button" className="text-button" disabled={args.length >= 64} onClick={() => setArgs([...args, { id: ++rowId.current, value: "" }])}>{t("attach.add-argument")}</button>
        </> : <>
          {url.startsWith("http:") && <p className="warning-text">{t("attach.http-does-not-encrypt-the")}</p>}
          <p className="muted-help">{t("attach.extra-http-headers-are-optional")}</p>
          {headers.map((header, index) => <div key={header.id} className="form-grid">
            <label>{t("attach.header-name") + " "}{index + 1}<input maxLength={64} value={header.name} onChange={(event) => setHeaders(headers.map((row) => row.id === header.id ? { ...row, name: event.target.value, sensitive: sensitive(row) } : row))} /></label>
            <label>{t("attach.header-value") + " "}{index + 1}<input type={sensitive(header) ? "password" : "text"} maxLength={2048} autoComplete={sensitive(header) ? "new-password" : "off"} value={header.value} onChange={(event) => setHeaders(headers.map((row) => row.id === header.id ? { ...row, value: event.target.value } : row))} /></label>
            <label><input type="checkbox" checked={sensitive(header)} disabled={protectedName.test(header.name)} onChange={(event) => setHeaders(headers.map((row) => row.id === header.id ? { ...row, sensitive: event.target.checked, value: event.target.checked ? row.value : "" } : row))} />{" " + t("attach.secret-value") + " "}{index + 1}</label>
            <button type="button" className="button secondary" aria-label={t("attach.remove-header", { v0: index + 1 })} onClick={() => setHeaders(headers.filter((row) => row.id !== header.id))}>{t("attach.remove")}</button>
          </div>)}
          <button type="button" className="text-button" disabled={headers.length >= 12} onClick={() => setHeaders([...headers, { id: ++rowId.current, name: "", value: "", sensitive: false }])}>{t("attach.add-header")}</button>
          <details className="technical-details"><summary>{t("attach.advanced")}</summary><label><input type="checkbox" checked={sse} onChange={(event) => setSse(event.target.checked)} />{" " + t("attach.legacy-sse-transport")}</label></details>
        </>}
      </fieldset>}
      {error && <p role="alert" className="warning-text">{error}</p>}
      <div className="connect-actions">
        {!submitted || failed.length > 0 ? <button className="button primary" type="submit" disabled={busy || loading || confirmation.length === 0}>{submitted ? t("attach.retry-failed-connections-only") : t("attach.check-and-connect")}</button> : null}
        <button type="button" className="button secondary" disabled={busy || loading} onClick={() => void refresh()}>{t("attach.refresh-status")}</button>
      </div>
    </form>}
    {busy && <p role="status">{t("attach.processing-requests")}</p>}
    {results.length > 0 && <ul aria-label={t("attach.connection-results")} aria-live="polite">{results.map((row) => {
      const machine = machines.find(({ target }) => target === row.target);
      return <li key={row.target}><strong>{machine ? machineName(machine) : row.target}</strong> · {row.ref} · {row.state === "applied" ? t("attach.connected") : row.state === "waiting" ? t("attach.waiting-for-sign-in") : t("attach.error")}
        {` · ${healthLabel[row.health] ?? t("attach.not-checked-yet")}`}
        {row.warning === "unencrypted_http" && <span>{" " + t("attach.unencrypted-http")}</span>}
        {row.note && <span> · {row.note}</span>}
        {row.tools && row.tools.length > 0 && <><p>{t("attach.agents-can-now")}</p><McpToolList tools={row.tools} /></>}
        {row.link && <> · <a href={row.link} target="_blank" rel="noopener noreferrer">{t("attach.authorize-with-oauth")}</a></>}
      </li>;
    })}</ul>}
  </section>;
}
