import { copyOr, locale, t } from "./i18n";
import LanguagePicker, { usePanelLanguage } from "./LanguagePicker";
import { logicalConnections, shortId } from "./connections";
import { formatTimestamp } from "./ui/format";
import JobsScreen from "./JobsScreen";
import AgentsScreen from "./AgentsScreen";
import ResourcesScreen from "./ResourcesScreen";
import ToolsScreen from "./ToolsScreen";
import RawScreen from "./RawScreen";
import AuditScreen from "./AuditScreen";
import ActivityScreen from "./ActivityScreen";
import CallsScreen from "./CallsScreen";
import ConsoleScreen from "./ConsoleScreen";
import OverviewScreen from "./OverviewScreen";
import OverviewV2Screen from "./OverviewV2Screen";
import AccessOperations from "./AccessOperations";
import GrepMeshBrowserEnrollment from "./GrepMeshBrowserEnrollment";
import BootstrapLinks from "./BootstrapLinks";
import McpManageScreen from "./McpManageScreen";
import ProxyRouteScreen from "./ProxyRouteScreen";
import SecurityScreen from "./SecurityScreen";
import SecretsScreen from "./SecretsScreen";
import CapabilityPreferences from "./CapabilityPreferences";
import ProfilesScreen from "./ProfilesScreen";
import MachinesScreen from "./MachinesScreen";
import { useEffect, useRef, useState } from "react";
import {
  ApiError,
  byteLength,
  getAccessProfiles,
  getClients,
  getStoredMcpToken,
  setClientRole,
  listInstructionIds,
  requestInstructionSet,
  validInstructionId,
	getVirtualMCPs,
  getHubSettings,
  getSettingsHistory,
  rollbackHubSettings,
  getRegistryMaintenance,
  runRegistryCleanup,
  setAgentCleanupPolicy,
  getAgentTombstones,
  loadProxyRoute,
  saveProxyRoute,
  actOnProxyRoute,
  getHubDiagnose,
  startHubHandover,
  INSTRUCTION_LIMIT,
  issueMcpToken,
  putClientBinding,
  revokeMcpToken,
  rotateOAuth,
	setVirtualMCP,
  setHubSettings,
  rotateMcpToken,
  deleteClientBinding,
  type ClientInventoryItem,
  type TokenResponse,
  type AccessMode,
  type AccessProfile,
  type InstructionSet,
	type VirtualMCP,
  type HubSettingDefinition,
  type SettingsRevision,
  type CleanupCandidate,
  type AgentTombstone,
} from "./api";
import ConnectionsScreen from "./ConnectionsScreen";
import ConsentScreen, { type ConsentScreenProps } from "./ConsentScreen";
import NavigationIcon from "./NavigationIcon";
import "./styles.css";
import "./AdminV2.css";

type View = "secrets" | "system" | "agents-legacy" | "client-tools" | "consent" | "overview" | "activity" | "calls" | "requests" | "console" | "audit" | "raw" | "tools" | "resources" | "agents" | "jobs" | "mcpmanage" | "proxyroute" | "security" | "operations" | "instructions" | "profiles" | "clients" | "bootstrap" | "webhooks" | "auth" | "capabilities";
type LoadState = "loading" | "ready" | "empty" | "error" | "stale";

type NavigationSection = {
  id: string;
  label: string;
  target: View;
  views: readonly View[];
};

/** Rare and technical pages wait behind «Ещё» so that the everyday ones fit in a row. */
type ContextLink = { id: View; label: string; rare?: true };

const primaryNavigation: NavigationSection[] = [
  { id: "overview", get label() { return t("nav.overview"); }, target: "overview", views: ["overview"] },
  { id: "connections", get label() { return t("nav.connections"); }, target: "clients", views: ["clients"] },
  { id: "profiles", get label() { return t("nav.profiles"); }, target: "profiles", views: ["profiles"] },
  { id: "secrets", get label() { return t("nav.secrets"); }, target: "secrets", views: ["secrets"] },
  { id: "infrastructure", get label() { return t("nav.machines-and-mcp"); }, target: "agents", views: ["agents"] },
  { id: "activity", get label() { return t("nav.activity"); }, target: "calls", views: ["calls", "activity", "requests", "console", "jobs", "tools", "audit", "operations", "raw"] },
];

const contextualNavigation: Partial<Record<string, ContextLink[]>> = {
  activity: [
    { id: "calls", get label() { return t("nav.commands"); } },
    { id: "activity", get label() { return t("nav.timeline"); } },
    { id: "jobs", get label() { return t("nav.tasks"); } },
    { id: "operations", get label() { return t("nav.access-changes"); } },
    { id: "requests", get label() { return t("nav.requests"); }, rare: true },
    { id: "audit", get label() { return t("nav.security-events"); }, rare: true },
    { id: "console", get label() { return t("nav.application-logs"); }, rare: true },
    { id: "tools", get label() { return t("nav.run-a-command"); }, rare: true },
    { id: "raw", get label() { return t("nav.technical-data"); }, rare: true },
  ],
  settings: [
    { id: "capabilities", get label() { return t("nav.system-settings"); } },
    { id: "instructions", get label() { return t("nav.instructions"); } },
    { id: "webhooks", get label() { return t("nav.automation"); } },
    { id: "bootstrap", get label() { return t("nav.external-agents"); } },
    { id: "security", get label() { return t("nav.security"); } },
    { id: "system", get label() { return t("nav.versions-and-updates"); } },
    { id: "client-tools", get label() { return t("nav.tokens-and-access"); }, rare: true },
    { id: "auth", get label() { return t("nav.connection"); }, rare: true },
    { id: "agents-legacy", get label() { return t("nav.server-diagnostics"); }, rare: true },
    { id: "mcpmanage", get label() { return t("nav.mcp-services"); }, rare: true },
    { id: "resources", get label() { return t("nav.mcp-resources"); }, rare: true },
    { id: "proxyroute", get label() { return t("nav.proxy-route"); }, rare: true },
  ],
};

const settingsSection: NavigationSection = {
  id: "settings",
  get label() { return t("nav.settings"); },
  target: "capabilities",
  views: ["capabilities", "security", "instructions", "webhooks", "bootstrap", "client-tools", "auth", "agents-legacy", "mcpmanage", "resources", "proxyroute", "system"],
};


const allViews: readonly View[] = [
  "overview", "system", "agents", "agents-legacy", "activity", "calls", "requests", "console", "jobs", "operations", "mcpmanage", "tools", "resources", "proxyroute",
  "instructions", "profiles", "clients", "client-tools", "consent", "bootstrap", "webhooks", "auth", "capabilities",
  "security", "audit", "raw", "secrets",
];

function viewFromHash(): View {
  const hashView = window.location.hash.slice(1).split("?")[0];
  const view = (hashView === "settings" ? "capabilities" : hashView) as View;
  return allViews.includes(view) ? view : "overview";
}

function formatBytes(bytes: number): string {
  return t("instructions.size", { used: bytes, limit: INSTRUCTION_LIMIT });
}

function formatUpdated(value: string | null | undefined): string {
  if (value === null) return t("instructions.built-in");
  if (!value) return t("serverDiagnostics.no-data");
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return t("instructions.invalid-date");
  return new Intl.DateTimeFormat(locale(), { dateStyle: "medium", timeStyle: "short" }).format(date);
}

function stateLabel(state: LoadState): string {
  if (state === "loading") return t("instructions.loading");
  if (state === "ready") return t("instructions.ready");
  if (state === "empty") return t("serverDiagnostics.no-data");
  if (state === "stale") return t("instructions.stale");
  return t("operations.load-failed");
}

function InstructionsScreen() {
  const [ids, setIds] = useState(["default"]);
  const [selected, setSelected] = useState("default");
  const [name, setName] = useState("");
  const [listError, setListError] = useState(false);
  const generation = useRef(0);
  const [loadState, setLoadState] = useState<LoadState>("loading");
  const [profile, setProfile] = useState<InstructionSet | null>(null);
  const [draft, setDraft] = useState("");
  const [etag, setEtag] = useState<string | null>(null);
  const [feedback, setFeedback] = useState<{ kind: "success" | "conflict" | "error"; text: string } | null>(null);
  const [publishing, setPublishing] = useState(false);
  const [gptPrompt, setGptPrompt] = useState<string | null>(null);
  const [gptPromptError, setGptPromptError] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    let cancelled = false;
    const fillPlaceholders = (text: string): string => {
      const origin = window.location.origin;
      return text.split("{{OPENAPI_URL}}").join(`${origin}/actions/openapi.yaml`).split("{{MCP_URL}}").join(`${origin}/mcp`);
    };
    fetch("/actions/instructions.md")
      .then((response) => { if (response.ok) return response.text(); throw new Error(response.status === 404 ? t("instructions.doc-not-found") : response.status === 403 ? t("instructions.doc-forbidden") : t("instructions.hub-error", { status: response.status })); })
      .then((text) => { if (!cancelled) setGptPrompt(fillPlaceholders(text)); })
      .catch((error: unknown) => { if (!cancelled) setGptPromptError(error instanceof TypeError ? t("instructions.doc-network-error") : error instanceof Error ? error.message : t("instructions.doc-failed")); });
    return () => { cancelled = true; };
  }, []);

  async function copyGptPrompt(): Promise<void> {
    if (!gptPrompt) return;
    try {
      await navigator.clipboard.writeText(gptPrompt);
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    } catch {
      setCopied(false);
    }
  }

  async function load(id: string): Promise<void> {
    const current = ++generation.current;
    setSelected(id);
    setProfile(null);
    setDraft("");
    setName("");
    setEtag(null);
    setFeedback(null);
    if (!id) {
      setLoadState("ready");
      return;
    }
    setLoadState("loading");
    try {
      const result = await requestInstructionSet(id);
      if (current !== generation.current) return;
      setProfile(result.value);
      setDraft(result.value.content);
      setEtag(result.etag);
      setLoadState("ready");
    } catch (error) {
      if (current !== generation.current) return;
      setLoadState(error instanceof ApiError && error.status === 404 ? "empty" : "error");
      setFeedback({ kind: "error", text: error instanceof Error ? error.message : t("instructions.load-failed") });
    }
  }

  useEffect(() => {
    void load("default");
    void listInstructionIds().then(items => setIds(old => [...new Set([...old, ...items])])).catch(() => setListError(true));
  }, []);

  const bytes = byteLength(draft);
  const overLimit = bytes > INSTRUCTION_LIMIT;
  const dirty = draft !== (profile?.content ?? "");
  const target = selected || name.trim();
  const invalidName = !selected && (!validInstructionId(target) || ids.includes(target));
  const canPublish = dirty && !publishing && !overLimit && !invalidName && (!selected || !!etag);

  function choose(id: string) {
    if (!dirty || window.confirm(t("instructions.discard"))) void load(id);
  }

  async function publish(): Promise<void> {
    if (!canPublish) return;
    setPublishing(true);
    setFeedback(null);
    try {
      const result = await requestInstructionSet(target, { content: draft, etag: etag ?? "*" });
      if (!selected) {
        setIds(old => [...new Set([...old, target])]);
        setSelected(target);
      }
      setProfile(result.value);
      setDraft(result.value.content);
      setEtag(result.etag);
      setFeedback({ kind: "success", text: t("instructions.published") });
    } catch (error) {
      if (error instanceof ApiError && error.status === 412) {
        setFeedback({ kind: selected ? "conflict" : "error", text: selected ? t("instructions.publish-conflict") : t("instructions.duplicate-set") });
      } else {
        setFeedback({ kind: "error", text: error instanceof Error ? error.message : t("instructions.publish-failed") });
      }
    } finally {
      setPublishing(false);
    }
  }

  return (
    <>
      <header className="topbar">
        <div><h1>{t("nav.instructions")}</h1></div>
      </header>
      <div className="content-wrap">
        <section className="intro">
          <div>
            
            
            <p className="lede">{t("instructions.description")}</p>
          </div>
          <div className={`data-badge state-${loadState}`} role="status"><span className="state-dot" aria-hidden="true" />{stateLabel(loadState)}</div>
        </section>
        <section className="profile-grid" aria-label={t("instructions.gpt-instructions")}>
          <div className="editor-card card">
            <div className="card-heading"><div><h3>{t("instructions.custom-gpt")}</h3><p className="muted">{t("instructions.paste-instructions")}</p></div><span className="chip">{t("instructions.actions-only")}</span></div>
            {gptPrompt === null ? (
              <div className="state-panel" role="status"><strong>{gptPromptError ? t("instructions.gpt-load-error") : t("instructions.gpt-loading")}</strong>{gptPromptError && <span>{gptPromptError}</span>}</div>
            ) : (
              <>
                <label className="editor-label" htmlFor="custom-gpt-prompt">{t("instructions.gpt-document")}</label>
                <textarea id="custom-gpt-prompt" readOnly value={gptPrompt} spellCheck={false} />
                <div className="editor-footer"><span className="editor-hint">{t("instructions.endpoint-contract")}</span></div>
                <div className="action-row"><a className="button secondary" href="/actions/openapi.yaml">{t("instructions.open-openapi")}</a><button className="button primary" type="button" onClick={() => void copyGptPrompt()}>{copied ? t("secretReveal.copied") : t("instructions.copy")}</button></div>
              </>
            )}
          </div>
          <aside className="details-column" aria-label={t("instructions.gpt-details")}><div className="note-card"><span className="note-icon" aria-hidden="true">i</span><p><strong>{t("instructions.gpt-boundary")}</strong><br />{t("instructions.gpt-boundary-detail")}</p></div></aside>
        </section>
        <section className="profile-grid">
          <div className="editor-card card">
            <div className="card-heading">
              <select aria-label={t("profiles.instructions")} value={selected} disabled={publishing} onChange={event => choose(event.target.value)}>
                {!selected && <option value="">{t("instructions.new-set")}</option>}
                {ids.map(id => <option key={id} value={id}>{id}</option>)}
              </select>
              <button className="button secondary" type="button" disabled={publishing || !selected} onClick={() => choose("")}>{t("instructions.new-set")}</button>
              {dirty && <span className="chip chip-dirty">{t("instructions.unpublished")}</span>}
            </div>
            {listError && <p role="alert">{t("instructions.list-failed")}</p>}
            {!selected && <label>{t("instructions.new-set-name")}<input disabled={publishing} value={name} onChange={event => setName(event.target.value)} /></label>}
            {invalidName && name && <p role="alert">{t("instructions.invalid-name")}</p>}
            <p className="muted">{t("instructions.select-in-profiles")}</p>
            {loadState === "loading" && <div className="state-panel" role="status"><span className="loader" aria-hidden="true" />{t("profiles.loading-profile")}</div>}
            {(loadState === "error" || loadState === "empty") && <div className="state-panel state-error" role="alert"><strong>{t("instructions.set-failed")}</strong><span>{feedback?.text}</span><button className="button secondary" type="button" onClick={() => void load(selected)}>{t("instructions.retry")}</button></div>}
            {loadState === "ready" && <>
              <label className="editor-label" htmlFor="instructions">{t("instructions.text")}</label>
              <textarea id="instructions" disabled={publishing} value={draft} onChange={(event) => setDraft(event.target.value)} aria-describedby="byte-count editor-help" spellCheck="false" />
              <div className="editor-footer"><span id="byte-count" className={overLimit ? "byte-count warning" : "byte-count"}>{formatBytes(bytes)}{overLimit && <span> {t("instructions.over-limit", { limit: INSTRUCTION_LIMIT / 1024 })}</span>}</span><span id="editor-help" className="editor-hint">{t("instructions.markdown")}</span></div>
              <div className="action-row"><div className="publish-status" aria-live="polite">{feedback && <span className={feedback.kind === "success" ? "success-text" : "warning-text"}>{feedback.text}</span>}</div><button className="button primary" type="button" onClick={() => void publish()} disabled={!canPublish}>{publishing ? t("instructions.publishing") : t("instructions.publish")}</button></div>
              {feedback?.kind === "conflict" && <button className="reload-link" type="button" onClick={() => choose(selected)}>{t("profiles.reload-latest")}</button>}
            </>}
          </div>
          <aside className="details-column" aria-label={t("instructions.details")}><div className="card detail-card"><h3>{target || t("instructions.draft")}</h3><dl><div><dt>{t("instructions.version")}</dt><dd>{profile?.version.slice(0, 12) ?? t("serverDiagnostics.no-data")}</dd></div><div><dt>{t("instructions.updated")}</dt><dd>{profile ? formatUpdated(profile.updated_at) : t("serverDiagnostics.no-data")}</dd></div><div><dt>{t("instructions.draft-size")}</dt><dd>{loadState === "ready" ? formatBytes(bytes) : t("serverDiagnostics.no-data")}</dd></div></dl></div><div className="note-card"><span className="note-icon" aria-hidden="true">i</span><p><strong>{t("instructions.boundary")}</strong><br />{t("instructions.boundary-detail")}</p></div></aside>
        </section>
      </div>
    </>
  );
}

function clientKindLabel(kind: string): string {
  if (kind === "durable") return t("newConnection.connection-token");
  if (kind === "managed_jwt") return t("legacyToken.jwt");
  if (kind === "oauth_refresh") return t("legacyToken.oauth-refresh");
  if (kind === "configured_opaque_migration") return t("legacyToken.config-key");
  if (kind === "legacy_ctl") return t("legacyToken.legacy-ctl");
  if (kind === "oauth") return "OAuth";
  return kind;
}

function clientStatusLabel(status: string): string {
  if (status === "active") return t("legacyToken.active");
  if (status === "revoked") return t("legacyToken.revoked");
  if (status === "expired") return t("legacyToken.expired");
  if (status === "registered") return t("legacyToken.registered");
  if (status === "unregistered") return t("legacyToken.unregistered");
  return status;
}

function scopeForAccessMode(mode: AccessMode): string {
  return mode === "readonly" ? ["gptadmin.read", "gptadmin.inspect"].join(" ") : ["gptadmin.read", "gptadmin.exec"].join(" ");
}

function accessModeLabel(mode: AccessMode | null): string {
  if (mode === "readonly") return t("profiles.preset-readonly");
  if (mode === "full") return t("profiles.full-access");
  return t("legacyToken.mode-unset");
}

// Hub отдаёт mcp_url = origin + "/mcp" вместе с issue/rotate/value. Если поле
// отсутствует, адрес выводится из origin, с которого отдана сама панель.
function hubMcpUrl(token: TokenResponse | null): string {
  const fromHub = token?.mcp_url?.trim();
  return fromHub || `${window.location.origin}/mcp`;
}

function authorizationValue(accessToken: string): string {
  return `Bearer ${accessToken}`;
}

function authorizationHeader(accessToken: string): string {
  return `Authorization: ${authorizationValue(accessToken)}`;
}

// Keep this paste-ready protocol configuration independent of the UI language.
function mcpServerConfig(url: string, accessToken: string): string {
  return JSON.stringify({
    mcpServers: {
      gptadmin: {
        type: "http",
        url,
        headers: { Authorization: authorizationValue(accessToken) },
      },
    },
  }, null, 2);
}

function ClientsScreen({ token, setToken }: { token: TokenResponse | null; setToken: (value: TokenResponse | null) => void }) {
  const [loadState, setLoadState] = useState<LoadState>("loading");
  const [filter, setFilter] = useState("");
  const [showInactive, setShowInactive] = useState(false);
  const linkedConnection = new URLSearchParams(window.location.hash.split("?")[1] ?? "").get("connection");
  const [clients, setClients] = useState<ClientInventoryItem[]>([]);
  const [profiles, setProfiles] = useState<AccessProfile[]>([]);
  const [issueRole, setIssueRole] = useState("client");
  const [selectedRole, setSelectedRole] = useState("client");
  const [clientId, setClientId] = useState("managed-client");
  const [issueProfileId, setIssueProfileId] = useState("");
  const [ttlDays, setTtlDays] = useState("7");
  const [accessMode, setAccessMode] = useState<AccessMode>("readonly");
  const [selectedClientId, setSelectedClientId] = useState<string | null>(null);
  const [selectedProfileId, setSelectedProfileId] = useState("");
  const [message, setMessage] = useState<string | null>(null);
  const [issuing, setIssuing] = useState(false);
  const issueInputRef = useRef<HTMLInputElement | null>(null);
  const [issueFormOpen, setIssueFormOpen] = useState(true);
  const pendingIssueFocusRef = useRef(false);
  const tokenCalloutRef = useRef<HTMLDivElement | null>(null);
  const scrolledTokenRef = useRef<string | null>(null);
  // issue-token не отдаёт scope и метку истечения, поэтому запоминаем, чем
  // именно этот выпуск был заказан, и помечаем срок как ожидаемый.
  const [issued, setIssued] = useState<{ tokenId: string; accessMode: AccessMode; ttlDays: number; issuedAtMs: number } | null>(null);
  const [mutating, setMutating] = useState(false);

  async function load(): Promise<void> {
    setLoadState("loading");
    setMessage(null);
    try {
      const [clientResult, profileResult] = await Promise.all([getClients(), getAccessProfiles()]);
      setClients(clientResult);
      setProfiles(profileResult);
      const connections = logicalConnections(clientResult);
      setSelectedClientId((current) => {
        const id = current || linkedConnection;
        return id && connections.some((client) => client.id === id) ? id : connections[0]?.id ?? null;
      });
      setLoadState(clientResult.length ? "ready" : "empty");
    } catch (error) {
      setLoadState("error");
      setMessage(error instanceof Error ? error.message : t("legacyToken.load-failed"));
    }
  }

  useEffect(() => { void load(); }, []);

  async function issueToken(): Promise<void> {
    if (!clientId.trim() || issuing) return;
    setIssuing(true);
    setMessage(null);
    try {
      const requestedTtlDays = Math.max(1, Number(ttlDays) || 7);
      const issuedAtMs = Date.now();
      const expiresAtSeconds = Math.floor((issuedAtMs + requestedTtlDays * 86_400_000) / 1000);
      const result = await issueMcpToken({ client_id: clientId.trim(), ttl_days: requestedTtlDays, access_mode: accessMode, profile_id: issueProfileId || undefined, role: issueRole });
      setIssued({ tokenId: result.token_id, accessMode: result.access_mode ?? accessMode, ttlDays: requestedTtlDays, issuedAtMs });
      setToken(result);
      setClients((items) => [...items, { id: result.token_id, client_id: result.client_id || clientId, role: issueRole, token_kind: "durable", status: "active", access_mode: accessMode, profile_id: issueProfileId || null, scope: scopeForAccessMode(accessMode), redirect_uris: [], issued_at: null, created_at: expiresAtSeconds, expires_at: expiresAtSeconds, revoked_at: null }]);
      setSelectedClientId(result.token_id);
      setSelectedRole(issueRole);
      setSelectedProfileId(issueProfileId);
      setMessage(null);
    } catch (error) {
      setMessage(error instanceof Error ? error.message : t("legacyToken.issue-failed"));
    } finally {
      setIssuing(false);
    }
  }

  async function copyToken(): Promise<void> {
    if (!token) return;
    await navigator.clipboard?.writeText(token.access_token);
    setMessage(t("legacyToken.token-copied"));
  }

  async function copyAuthorizationHeader(): Promise<void> {
    if (!token) return;
    await navigator.clipboard?.writeText(authorizationHeader(token.access_token));
    setMessage(t("legacyToken.header-copied"));
  }

  async function copyServerConfig(): Promise<void> {
    if (!token) return;
    await navigator.clipboard?.writeText(mcpConfig);
    setMessage(t("legacyToken.config-copied"));
  }

  function focusIssueForm(): void {
    pendingIssueFocusRef.current = true;
    setIssueFormOpen(true);
    issueInputRef.current?.focus();
    issueInputRef.current?.scrollIntoView?.({ block: "center" });
  }

  // Форма может быть закрыта: после повторного открытия поле нужно сфокусировать,
  // а результат выпуска — показать рядом с формой, а не прокручивать список клиентов.
  useEffect(() => {
    if (issueFormOpen && pendingIssueFocusRef.current) {
      pendingIssueFocusRef.current = false;
      issueInputRef.current?.focus();
      issueInputRef.current?.scrollIntoView?.({ block: "center" });
    }
  }, [issueFormOpen]);

  useEffect(() => {
    if (!token || scrolledTokenRef.current === token.token_id) return;
    scrolledTokenRef.current = token.token_id;
    tokenCalloutRef.current?.scrollIntoView?.({ block: "nearest" });
  }, [token]);

  const profileName = (profileId: string | null): string => profiles.find((profile) => profile.id === profileId)?.name ?? profileId ?? t("legacyToken.unbound");
  const connections = logicalConnections(clients);
  const visibleClients = connections.filter((client) => (showInactive || client.id === selectedClientId || !["revoked", "expired"].includes(client.status)) && `${client.label} ${client.client_id} ${client.id}`.toLowerCase().includes(filter.toLowerCase()));
  const selectedClient = connections.find((client) => client.id === selectedClientId) ?? null;
  const canOperate = Boolean(selectedClient?.registered && selectedClient.token_kind !== "legacy_ctl" && !["revoked", "expired"].includes(selectedClient.status));
  const canManage = canOperate;
  const canBind = canManage && selectedClient?.binding_revision !== undefined;
  const canReveal = Boolean(selectedClient && !["oauth", "legacy_ctl"].includes(selectedClient.token_kind));
  useEffect(() => {
    const selected = logicalConnections(clients).find((client) => client.id === selectedClientId);
    setSelectedRole(selected?.role ?? "client");
    setSelectedProfileId(selected?.profile_id ?? "");
  }, [selectedClientId]);
  const supportsManagedActions = canOperate && ["managed_jwt", "durable"].includes(selectedClient?.token_kind ?? "");

  const issuedForToken = issued && token && issued.tokenId === token.token_id ? issued : null;
  const issuedClientRecord = token ? clients.find((client) => client.id === token.token_id) ?? null : null;
  const shownAccessMode: AccessMode | null = token?.access_mode ?? issuedClientRecord?.access_mode ?? issuedForToken?.accessMode ?? null;
  const shownScope = shownAccessMode ? scopeForAccessMode(shownAccessMode) : null;
  // Токен, выпущенный в этой сессии, ещё не подтверждён сервером: срок посчитан
  // из запрошенного TTL, поэтому и называется ожидаемым. Всё остальное — данные
  // инвентаря, и там срок отдаёт сам Hub.
  const expiryIsExpected = issuedForToken !== null;
  const expirySeconds = expiryIsExpected
    ? Math.floor((issuedForToken.issuedAtMs + issuedForToken.ttlDays * 86_400_000) / 1000)
    : issuedClientRecord?.expires_at ?? null;
  const hubUrl = hubMcpUrl(token);
  const mcpConfig = token ? mcpServerConfig(hubUrl, token.access_token) : "";

  function selectClient(client: ClientInventoryItem): void {
    setSelectedClientId(client.id);
    setSelectedRole(client.role || "client");
    setSelectedProfileId(client.profile_id ?? "");
    setMessage(null);
  }

  async function revealToken(): Promise<void> {
    if (!selectedClient || !canReveal || mutating) return;
    setMutating(true); setMessage(null);
    try { setToken(await getStoredMcpToken(selectedClient.id)); }
    catch (error) { setMessage(error instanceof Error ? error.message : t("legacyToken.no-saved-token")); }
    finally { setMutating(false); }
  }
  async function saveRole(): Promise<void> {
    if (!selectedClient || mutating) return;
    setMutating(true); setMessage(null);
    try {
      await setClientRole(selectedClient.id, selectedRole);
      const readback = await getClients();
      setClients(readback);
      if (logicalConnections(readback).find((client) => client.id === selectedClient.id)?.role !== selectedRole) {
        throw new Error(t("legacyToken.unconfirmed-role"));
      }
      setMessage(t("legacyToken.role-saved"));
    } catch (error) { setMessage(error instanceof Error ? error.message : t("legacyToken.role-failed")); }
    finally { setMutating(false); }
  }

  async function bindProfile(): Promise<void> {
    if (!selectedClient || !selectedProfileId || mutating || !canBind) return;
    const profile = profiles.find((item) => item.id === selectedProfileId);
    if (!profile) { setMessage(t("legacyToken.profile-unavailable")); return; }
    if (!window.confirm(t("legacyToken.confirm-bind", { connection: selectedClient.label, from: profileName(selectedClient.profile_id), to: profile.name || profile.id }))) return;
    setMutating(true);
    setMessage(null);
    try {
      await putClientBinding(selectedClient.id, selectedProfileId, profile.version, selectedClient.binding_revision ?? 0);
      const readback = await getClients();
      setClients(readback);
      if (logicalConnections(readback).find((client) => client.id === selectedClient.id)?.profile_id !== selectedProfileId) {
        throw new Error(t("legacyToken.unconfirmed-binding"));
      }
      setMessage(t("legacyToken.profile-bound"));
    } catch (error) {
      setMessage(error instanceof Error ? error.message : t("legacyToken.bind-failed"));
    } finally {
      setMutating(false);
    }
  }

  async function unbindProfile(): Promise<void> {
    if (!selectedClient || !selectedClient.profile_id || mutating || !canBind) return;
    if (!window.confirm(t("legacyToken.confirm-unbind", { profile: profileName(selectedClient.profile_id), connection: selectedClient.label }))) return;
    setMutating(true);
    setMessage(null);
    try {
      await deleteClientBinding(selectedClient.id, selectedClient.binding_revision ?? 0);
      const readback = await getClients();
      setClients(readback);
      const saved = logicalConnections(readback).find((client) => client.id === selectedClient.id);
      if (!saved || saved.profile_id) throw new Error(t("legacyToken.unconfirmed-unbind"));
      setSelectedProfileId("");
      setMessage(t("legacyToken.profile-unbound"));
    } catch (error) {
      setMessage(error instanceof Error ? error.message : t("legacyToken.unbind-failed"));
    } finally {
      setMutating(false);
    }
  }

  async function rotateToken(): Promise<void> {
    if (!selectedClient || !supportsManagedActions || mutating) return;
    setMutating(true);
    setMessage(null);
    try {
      setToken(await rotateMcpToken(selectedClient.id));
    } catch (error) {
      setMessage(error instanceof Error ? error.message : t("legacyToken.rotate-failed"));
    } finally {
      setMutating(false);
    }
  }

  async function revokeToken(): Promise<void> {
    if (!selectedClient || !supportsManagedActions || mutating) return;
    setMutating(true);
    setMessage(null);
    try {
      await revokeMcpToken(selectedClient.id);
      setClients((current) => current.map((client) => client.id === selectedClient.id ? { ...client, status: "revoked" } : client));
      setMessage(t("legacyToken.token-revoked"));
    } catch (error) {
      setMessage(error instanceof Error ? error.message : t("legacyToken.revoke-failed"));
    } finally {
      setMutating(false);
    }
  }

  return (
    <>
      <header className="topbar"><div><h1>{t("nav.tokens-and-access")}</h1></div><button className="button primary topbar-action" type="button" onClick={focusIssueForm}>{t("legacyToken.new-client")}</button><button className="button secondary topbar-action" type="button" onClick={() => void load()}>{t("operations.refresh")}</button></header>
      <div className="content-wrap">
        <GrepMeshBrowserEnrollment onEnabled={() => { void load(); }} />
        <section className="intro"><div><p className="lede">{t("legacyToken.description")}</p></div><div className={`data-badge state-${loadState}`} role="status"><span className="state-dot" aria-hidden="true" />{loadState === "loading" ? t("legacyToken.loading") : stateLabel(loadState)}</div></section>
        {message && <div className="state-panel state-error card standalone-state" role="alert"><span>{message}</span></div>}
        {loadState === "loading" && <div className="state-panel card standalone-state" role="status"><span className="loader" aria-hidden="true" />{t("legacyToken.loading")}</div>}
        {loadState === "error" && <div className="state-panel card standalone-state state-error" role="alert"><strong>{t("legacyToken.list-failed")}</strong><button className="button secondary" type="button" onClick={() => void load()}>{t("instructions.retry")}</button></div>}
        {loadState === "empty" && <div className="empty-card card"><span className="empty-mark" aria-hidden="true">+</span><h3>{t("legacyToken.no-clients")}</h3><p>{t("legacyToken.empty-hint")}</p></div>}
        {selectedClient?.registered && <p className="field-help">{t("legacyToken.selected-rights", { role: selectedClient.role === "owner" ? t("accessLevel.owner") : selectedClient.role === "admin" ? t("security.admin") : selectedClient.role === "client" ? t("serverDiagnostics.client") : t("legacyToken.no-role"), profile: profileName(selectedClient.profile_id) })}</p>}
        {selectedClient && !canBind && <p className="field-help" role="status">{!selectedClient.registered ? t("legacyToken.unregistered-bind") : selectedClient.token_kind === "legacy_ctl" ? t("legacyToken.service-bind") : ["revoked", "expired"].includes(selectedClient.status) ? t("legacyToken.inactive-bind") : t("legacyToken.no-binding-revision")}</p>}
        {(loadState === "ready" || loadState === "empty") && <div className="clients-grid"><section className="card client-inventory" aria-labelledby="client-inventory-title"><div className="card-heading"><div><h3 id="client-inventory-title">{t("legacyToken.registered-clients")}</h3></div><span className="chip">{t("legacyToken.connection-count", { count: connections.length })}</span></div><div className="connection-filters"><label>{t("legacyToken.find-connection")}<input type="search" value={filter} onChange={(event) => setFilter(event.target.value)} placeholder={t("legacyToken.find-hint")} /></label><label className="inline-check"><input type="checkbox" checked={showInactive} onChange={(event) => setShowInactive(event.target.checked)} />{t("legacyToken.show-inactive")}</label></div>
          {linkedConnection && <p className="connection-notice">{t("legacyToken.link-selection")}</p>}
          <div className="client-list">{visibleClients.map((client) => <article className={`client-row ${selectedClientId === client.id ? "selected" : ""}`} key={client.id} data-connection-id={client.id}>
            <div className="client-identity"><strong>{client.label}</strong><span>{clientKindLabel(client.token_kind)} · {clientStatusLabel(client.status)}</span><small className="connection-id" title={client.id}>{t("connections.id")}: {shortId(client.id)}</small></div>
            <button className="text-button" type="button" onClick={() => selectClient(client)} aria-label={t("legacyToken.select-connection", { id: client.client_id })}>{selectedClientId === client.id ? t("legacyToken.selected") : t("legacyToken.select")}</button>
            <dl><div><dt>{t("legacyToken.role")}</dt><dd>{client.role === "owner" ? t("accessLevel.owner") : client.role === "admin" ? t("security.admin") : t("serverDiagnostics.client")}</dd></div><div><dt>{t("proxyRoute.profile")}</dt><dd>{profileName(client.profile_id)}</dd></div><div><dt>{t("profiles.mode")}</dt><dd>{accessModeLabel(client.access_mode)}</dd></div><div><dt>{t("legacyToken.expires")}</dt><dd>{client.expires_at ? formatTimestamp(client.expires_at) : t("legacyToken.expiry-unset")}</dd></div></dl>
            {client.credentials.length > 0 && <details className="connection-history"><summary>{t("legacyToken.oauth-history", { count: client.credentials.length })}</summary><p>{t("legacyToken.oauth-history-hint")}</p>{client.credentials.map((credential) => <div className="credential-history-row" key={credential.id}><code title={credential.id}>{shortId(credential.id)}</code><span>{clientStatusLabel(credential.status)}</span><time>{credential.issued_at ? new Date(credential.issued_at * 1000).toLocaleString(locale()) : t("legacyToken.date-missing")}</time></div>)}</details>}
          </article>)}{!visibleClients.length && <p className="muted">{t("legacyToken.no-matching-connections")}</p>}</div></section><section className="card client-controls" aria-labelledby="client-controls-title"><h3 id="client-controls-title">{t("legacyToken.access-and-token")}</h3>{selectedClient ? <><p className="selected-connection-name">{selectedClient.label} · {clientKindLabel(selectedClient.token_kind)}</p><code className="connection-full-id">{selectedClient.id}</code>{selectedClient.token_kind === "oauth" && <p className="field-help">{t("legacyToken.oauth-role-hint")}</p>}<label>{t("legacyToken.selected-role")}<select aria-label={t("legacyToken.selected-role")} value={selectedRole} onChange={(event) => setSelectedRole(event.target.value)}><option value="client">{t("legacyToken.client-role")}</option><option value="admin">{t("legacyToken.admin-role")}</option><option value="owner">{t("legacyToken.owner-role")}</option></select></label><div className="button-row"><button className="button secondary" type="button" onClick={() => void saveRole()} disabled={mutating || !canManage}>{t("legacyToken.save-role")}</button><button className="button secondary" type="button" onClick={() => void revealToken()} disabled={mutating || !canReveal}>{t("legacyToken.show-stored-token")}</button></div><label>{t("legacyToken.selected-profile")}<select value={selectedProfileId} onChange={(event) => setSelectedProfileId(event.target.value)}><option value="">{t("legacyToken.no-profile")}</option>{profiles.map((profile) => <option value={profile.id} key={profile.id}>{profile.name || profile.id}</option>)}</select></label><div className="button-row"><button className="button secondary" type="button" onClick={() => void bindProfile()} disabled={!selectedProfileId || mutating || !canBind}>{t("legacyToken.bind-profile")}</button><button className="button secondary" type="button" onClick={() => void unbindProfile()} disabled={!selectedClient.profile_id || mutating || !canBind}>{t("legacyToken.unbind-profile")}</button></div><div className="button-row"><button className="button secondary" type="button" onClick={() => void rotateToken()} disabled={!supportsManagedActions || mutating}>{t("legacyToken.rotate-token")}</button><button className="button danger" type="button" onClick={() => void revokeToken()} disabled={!supportsManagedActions || mutating}>{t("legacyToken.revoke-token")}</button></div>{!supportsManagedActions && <p className="field-help">{t("legacyToken.no-managed-operations")}</p>}</> : <p className="muted">{t("legacyToken.choose-client")}</p>}</section></div>}<section className="card token-issue-card" aria-labelledby="issue-title"><div className="card-heading"><div><h3 id="issue-title">{t("legacyToken.issue-heading")}</h3></div>{issueFormOpen && <button className="button secondary" type="button" onClick={() => setIssueFormOpen(false)}>{t("secretForm.cancel")}</button>}</div>{issueFormOpen ? <><p className="muted">{t("legacyToken.issue-description")}</p><label>{t("legacyToken.new-profile")}<select aria-label={t("legacyToken.new-profile")} value={issueProfileId} onChange={(event) => setIssueProfileId(event.target.value)}><option value="">{t("legacyToken.token-rights")}</option>{profiles.map((profile) => <option value={profile.id} key={profile.id}>{profile.name || profile.id}</option>)}</select></label><label>{t("legacyToken.new-role")}<select aria-label={t("legacyToken.new-role")} value={issueRole} onChange={(event) => { setIssueRole(event.target.value); if (event.target.value !== "client") setAccessMode("full"); }}><option value="client">{t("serverDiagnostics.client")}</option><option value="admin">{t("security.admin")}</option><option value="owner">{t("accessLevel.owner")}</option></select></label><p className="field-help">{t("legacyToken.admin-role-hint")}</p><label>{t("legacyToken.client-id")}<input ref={issueInputRef} value={clientId} onChange={(event) => setClientId(event.target.value)} /></label><label>{t("legacyToken.ttl")}<input type="number" min="1" max="3650" value={ttlDays} onChange={(event) => setTtlDays(event.target.value)} /></label><label>{t("profiles.mode")}<select value={accessMode} onChange={(event) => setAccessMode(event.target.value as AccessMode)}><option value="readonly">{t("profiles.preset-readonly")}</option><option value="full">{t("profiles.full-access")}</option></select></label><button className="button primary" type="button" onClick={() => void issueToken()} disabled={!clientId.trim() || issuing}>{issuing ? t("legacyToken.issuing") : t("legacyToken.issue")}</button><p className="field-help">{t("legacyToken.scopes")} <code>{scopeForAccessMode(accessMode)}</code>. {t("legacyToken.configure-header")} <code>{t("legacyToken.header-example")}</code></p></> : <p className="muted">{t("legacyToken.issue-closed")}</p>}{!issueFormOpen && <button className="button secondary" type="button" onClick={focusIssueForm}>{t("legacyToken.open-form")}</button>}</section>
        {token && <div className="token-callout" role="alert" ref={tokenCalloutRef}><strong>{t("newConnection.connection-token")}</strong><span>{t("legacyToken.issued-token")}</span><code>{token.access_token}</code><p className="field-help">{t("legacyToken.mode-caption")} <code>{accessModeLabel(shownAccessMode)}</code></p><p className="field-help">{t("legacyToken.scopes-caption")} <code>{shownScope ?? t("legacyToken.scopes-unknown")}</code></p><p className="field-help">{expiryIsExpected ? t("legacyToken.expected-expiry") : t("legacyToken.expires")}: <code>{expirySeconds ? formatTimestamp(expirySeconds) : t("legacyToken.unknown")}</code></p><p className="field-help">{t("legacyToken.hub-url-caption")} <code>{hubUrl}</code></p><p className="field-help">{t("legacyToken.header-ready")}</p><code>{authorizationHeader(token.access_token)}</code><p className="field-help">{t("legacyToken.config-ready")}</p><code>{mcpConfig}</code><div className="button-row"><button className="button primary" type="button" onClick={() => void copyToken()}>{t("legacyToken.copy-bearer")}</button><button className="button secondary" type="button" onClick={() => void copyAuthorizationHeader()}>{t("legacyToken.copy-header")}</button><button className="button secondary" type="button" onClick={() => void copyServerConfig()}>{t("legacyToken.copy-config")}</button><button className="text-button" type="button" onClick={() => setToken(null)}>{t("secretReveal.hide")}</button></div></div>}
      </div>
    </>
  );
}

type WebhookRouteSummary = {
  id: string;
  kind: "mcp" | "prompt" | "shell";
  target: string;
  tool?: string;
  action_count: number;
  auth_mode: "hmac" | "token";
  callback_configured: boolean;
};

type WebhookRouteDraft = {
  id: string;
  authMode: "hmac" | "token";
  secret: string;
  signatureVersion: "v1" | "v2";
  maxSkewSeconds: string;
  kind: "mcp" | "prompt" | "shell";
  target: string;
  approvalMode: "" | "ask_before_write" | "bounded_autonomous";
  tool: string;
  argumentsJson: string;
  prompt: string;
  promptArg: string;
  command: string;
  cwd: string;
  additionalActions: WebhookActionDraft[];
  callbackUrl: string;
  callbackAuthMode: "none" | "token" | "hmac";
  callbackSecret: string;
};

type WebhookActionDraft = {
  kind: "mcp" | "prompt" | "shell";
  target: string;
  approvalMode: "" | "ask_before_write" | "bounded_autonomous";
  tool: string;
  argumentsJson: string;
  prompt: string;
  promptArg: string;
  command: string;
  cwd: string;
  delaySeconds: string;
};

type WebhookJob = {
  job_id: string;
  route_id: string;
  status: string;
  created_at?: string;
  started_at?: string;
  completed_at?: string;
  error?: string;
  callback_status?: string;
  result?: Record<string, unknown>;
};

type WebhookJobSummary = Omit<WebhookJob, "started_at" | "result">;

type WebhookJobOverview = {
  jobs?: WebhookJobSummary[];
  latest_by_route?: Record<string, WebhookJobSummary>;
};

function webhookStatusLabel(status?: string): string {
  if (status === "completed") return t("mcpManage.ready");
  if (status === "failed") return t("format.error");
  if (status === "running") return t("activity.in-progress");
  if (status === "accepted" || status === "queued") return t("activity.accepted");
  return status || t("webhook.never-run");
}

function webhookActionLabel(kind: WebhookRouteSummary["kind"]): string {
  if (kind === "shell") return t("webhook.server-command");
  if (kind === "prompt") return t("webhook.ai-request");
  return t("webhook.mcp-action");
}

function formatWebhookTime(value?: string): string {
  if (!value) return "—";
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString(locale(), { dateStyle: "short", timeStyle: "medium" });
}

const emptyWebhookRoute = (): WebhookRouteDraft => ({
  id: "",
  authMode: "hmac",
  secret: "",
  signatureVersion: "v2",
  maxSkewSeconds: "300",
  kind: "mcp",
  target: "hub",
  approvalMode: "",
  tool: "",
  argumentsJson: "{}",
  prompt: "",
  promptArg: "",
  command: "",
  cwd: "",
  additionalActions: [],
  callbackUrl: "",
  callbackAuthMode: "none",
  callbackSecret: "",
});

const emptyWebhookAction = (): WebhookActionDraft => ({
  kind: "mcp",
  target: "",
  approvalMode: "",
  tool: "",
  argumentsJson: "{}",
  prompt: "",
  promptArg: "",
  command: "",
  cwd: "",
  delaySeconds: "0",
});

async function webhookRequest<T>(path: string, init: RequestInit = {}): Promise<T> {
  const response = await fetch(path, {
    ...init,
    credentials: "same-origin",
    headers: {
      Accept: "application/json",
      ...(init.body ? { "Content-Type": "application/json" } : {}),
      ...init.headers,
    },
  });
  if (!response.ok) {
    let detail = t("api.http-status", { status: response.status });
    try {
      const body = await response.json() as { detail?: unknown };
      if (typeof body.detail === "string") detail = body.detail;
    } catch {
      // Keep the bounded status-only fallback; never persist an arbitrary body.
    }
    throw new ApiError(response.status, detail);
  }
  if (response.status === 204) return undefined as T;
  return response.json() as Promise<T>;
}

function asRouteSummary(value: unknown): WebhookRouteSummary | null {
  if (typeof value !== "object" || value === null) return null;
  const route = value as Record<string, unknown>;
  if (typeof route.id !== "string" || typeof route.kind !== "string" || typeof route.target !== "string") return null;
  if (route.kind !== "mcp" && route.kind !== "prompt" && route.kind !== "shell") return null;
  return {
    id: route.id,
    kind: route.kind,
    target: route.target,
    tool: typeof route.tool === "string" ? route.tool : undefined,
    action_count: typeof route.action_count === "number" && route.action_count > 0 ? route.action_count : 1,
    auth_mode: route.auth_mode === "token" ? "token" : "hmac",
    callback_configured: route.callback_configured === true,
  };
}

function scrubJobValue(value: unknown, depth = 0): unknown {
  if (depth >= 8) return t("webhook.depth-redaction");
  if (Array.isArray(value)) return value.map((item) => scrubJobValue(item, depth + 1));
  if (typeof value === "object" && value !== null) {
    return Object.fromEntries(Object.entries(value as Record<string, unknown>)
      .filter(([key]) => !/(secret|token|password|authorization|credential)/i.test(key))
      .map(([key, nested]) => [key, scrubJobValue(nested, depth + 1)]));
  }
  return value;
}

function visibleJobResult(result: Record<string, unknown>): Array<[string, string]> {
  return Object.entries(result)
    .filter(([key]) => !/(secret|token|password|authorization|credential)/i.test(key))
    .map(([key, value]) => [
      key,
      typeof value === "object" && value !== null
        ? JSON.stringify(scrubJobValue(value))
        : String(value),
    ]);
}

function WebhooksScreen() {
  const [loadState, setLoadState] = useState<LoadState>("loading");
  const [routes, setRoutes] = useState<WebhookRouteSummary[]>([]);
  const [draft, setDraft] = useState<WebhookRouteDraft>(emptyWebhookRoute);
  const [editingId, setEditingId] = useState<string | null>(null);
  const [editorOpen, setEditorOpen] = useState(false);
  const [feedback, setFeedback] = useState<{ ok: boolean; text: string } | null>(null);
  const [mutating, setMutating] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [jobId, setJobId] = useState("");
  const [job, setJob] = useState<WebhookJob | null>(null);
  const [jobMessage, setJobMessage] = useState<string | null>(null);
  const [checkingJob, setCheckingJob] = useState(false);
  const [recentJobs, setRecentJobs] = useState<WebhookJobSummary[]>([]);
  const [latestByRoute, setLatestByRoute] = useState<Record<string, WebhookJobSummary>>({});
  const [showHowItWorks, setShowHowItWorks] = useState(false);

  async function loadRoutes(): Promise<void> {
    setLoadState("loading");
    setFeedback(null);
    try {
      const response = await webhookRequest<{ routes?: unknown[] }>("/webhook-routes");
      const summaries = (response.routes ?? []).map(asRouteSummary).filter((route): route is WebhookRouteSummary => route !== null);
      setRoutes(summaries);
      setLoadState(summaries.length ? "ready" : "empty");
    } catch (error) {
      setLoadState("error");
      setFeedback({ ok: false, text: error instanceof Error ? error.message : t("webhook.load-failed") });
    }
  }

  async function loadJobOverview(): Promise<void> {
    try {
      const response = await webhookRequest<WebhookJobOverview>("/admin/api/webhook-jobs");
      setRecentJobs(response.jobs ?? []);
      setLatestByRoute(response.latest_by_route ?? {});
    } catch {
      // Route management still works if historical job summaries are unavailable.
    }
  }

  useEffect(() => { void loadRoutes(); void loadJobOverview(); }, []);

  function startCreate(): void {
    setEditorOpen(true);
    setEditingId(null);
    setDraft(emptyWebhookRoute());
    setConfirmDelete(false);
    setFeedback(null);
  }

  function startEdit(route: WebhookRouteSummary): void {
    setEditorOpen(true);
    setEditingId(route.id);
    setDraft({
      ...emptyWebhookRoute(),
      id: route.id,
      authMode: route.auth_mode,
      kind: route.kind,
      target: route.target,
      tool: route.tool ?? "",
      callbackAuthMode: route.callback_configured ? "hmac" : "none",
      additionalActions: Array.from({ length: Math.max(0, route.action_count - 1) }, emptyWebhookAction),
    });
    setConfirmDelete(false);
    setFeedback({ ok: false, text: t("webhook.edit-warning") });
  }

  function buildRoute(): Record<string, unknown> {
    const id = draft.id.trim();
    const secret = draft.secret.trim();
    if (!id || id.includes("/") || id.includes("\\")) throw new Error(t("webhook.bad-id"));
    if (!secret) throw new Error(t("webhook.secret-required"));
    if (!draft.target.trim()) throw new Error(t("webhook.target-required"));

    let argumentsValue: Record<string, unknown> | undefined;
    if (draft.argumentsJson.trim()) {
      const parsed = JSON.parse(draft.argumentsJson) as unknown;
      if (typeof parsed !== "object" || parsed === null || Array.isArray(parsed)) throw new Error(t("webhook.arguments-object"));
      argumentsValue = parsed as Record<string, unknown>;
    }

    const action: Record<string, unknown> = { kind: draft.kind, target: draft.target.trim() };
    if (draft.approvalMode) action.approval_mode = draft.approvalMode;
    if (draft.kind === "shell") {
      if (!draft.command.trim()) throw new Error(t("webhook.shell-command-required"));
      action.command = draft.command;
      if (draft.cwd.trim()) action.cwd = draft.cwd.trim();
    } else {
      if (!draft.tool.trim()) throw new Error(t("webhook.tool-required"));
      action.tool = draft.tool.trim();
      if (argumentsValue && Object.keys(argumentsValue).length) action.arguments = argumentsValue;
      if (draft.kind === "prompt") {
        if (!draft.prompt.trim()) throw new Error(t("webhook.prompt-required"));
        action.prompt = draft.prompt;
        if (draft.promptArg.trim()) action.prompt_arg = draft.promptArg.trim();
      }
    }

    const additionalActions = draft.additionalActions.map((additional, index) => {
      if (!additional.target.trim()) throw new Error(t("webhook.step-target", { step: index + 2 }));
      const action: Record<string, unknown> = { kind: additional.kind, target: additional.target.trim() };
      if (additional.approvalMode) action.approval_mode = additional.approvalMode;
      const delay = Number(additional.delaySeconds);
      if (!Number.isFinite(delay) || delay < 0) throw new Error(t("webhook.step-delay", { step: index + 2 }));
      if (delay > 0) action.delay_seconds = delay;
      if (additional.kind === "shell") {
        if (!additional.command.trim()) throw new Error(t("webhook.step-command", { step: index + 2 }));
        action.command = additional.command;
        if (additional.cwd.trim()) action.cwd = additional.cwd.trim();
      } else {
        if (!additional.tool.trim()) throw new Error(t("webhook.step-tool", { step: index + 2 }));
        action.tool = additional.tool.trim();
        if (additional.argumentsJson.trim()) {
          const parsed = JSON.parse(additional.argumentsJson) as unknown;
          if (typeof parsed !== "object" || parsed === null || Array.isArray(parsed)) throw new Error(t("webhook.step-args", { step: index + 2 }));
          action.arguments = parsed;
        }
        if (additional.kind === "prompt") {
          if (!additional.prompt.trim()) throw new Error(t("webhook.step-prompt", { step: index + 2 }));
          action.prompt = additional.prompt;
          if (additional.promptArg.trim()) action.prompt_arg = additional.promptArg.trim();
        }
      }
      return action;
    });

    const route: Record<string, unknown> = { id, ...(additionalActions.length ? { actions: [action, ...additionalActions] } : { action }) };
    if (draft.authMode === "hmac") {
      route.hmac_secret = secret;
      route.signature_version = draft.signatureVersion;
      const skew = Number(draft.maxSkewSeconds);
      if (Number.isFinite(skew) && skew > 0) route.max_skew_seconds = Math.floor(skew);
    } else {
      route.token = secret;
    }
    if (draft.callbackUrl.trim()) {
      const callback: Record<string, unknown> = { url: draft.callbackUrl.trim() };
      if (draft.callbackAuthMode !== "none") {
        if (!draft.callbackSecret.trim()) throw new Error(t("webhook.callback-secret-required"));
        callback[draft.callbackAuthMode === "token" ? "token" : "hmac_secret"] = draft.callbackSecret.trim();
      }
      route.callback = callback;
    }
    return route;
  }

  async function saveRoute(): Promise<void> {
    if (mutating) return;
    setMutating(true);
    setFeedback(null);
    try {
      const route = buildRoute();
      const replacing = editingId !== null;
      const path = replacing ? `/webhook-routes/${encodeURIComponent(editingId)}` : "/webhook-routes";
      const summary = asRouteSummary(await webhookRequest<unknown>(path, {
        method: replacing ? "PUT" : "POST",
        body: JSON.stringify(route),
      }));
      if (!summary) throw new Error(t("webhook.invalid-route"));
      setRoutes((current) => replacing ? current.map((item) => item.id === editingId ? summary : item) : [...current, summary]);
      setLoadState("ready");
      setEditingId(summary.id);
      setDraft((current) => ({ ...current, id: summary.id, secret: "", callbackSecret: "" }));
      setFeedback({ ok: true, text: replacing ? t("webhook.replaced") : t("webhook.created") });
    } catch (error) {
      setFeedback({ ok: false, text: error instanceof SyntaxError ? t("webhook.invalid-args-json") : error instanceof Error ? error.message : t("webhook.save-failed") });
    } finally {
      setMutating(false);
    }
  }

  async function deleteRoute(): Promise<void> {
    if (!editingId || mutating || !confirmDelete) return;
    const deletedId = editingId;
    setMutating(true);
    setFeedback(null);
    try {
      await webhookRequest<void>(`/webhook-routes/${encodeURIComponent(deletedId)}`, { method: "DELETE" });
      const remaining = routes.filter((route) => route.id !== deletedId);
      setRoutes(remaining);
      setLoadState(remaining.length ? "ready" : "empty");
      setDraft(emptyWebhookRoute());
      setEditingId(null);
      setEditorOpen(false);
      setConfirmDelete(false);
      setFeedback({ ok: true, text: t("webhook.deleted") });
    } catch (error) {
      setFeedback({ ok: false, text: error instanceof Error ? error.message : t("webhook.delete-failed") });
    } finally {
      setMutating(false);
    }
  }

  async function inspectJob(id: string = jobId): Promise<void> {
    const jobKey = id.trim();
    if (!jobKey || checkingJob) return;
    setCheckingJob(true);
    setJob(null);
    setJobMessage(null);
    try {
      setJob(await webhookRequest<WebhookJob>(`/admin/api/webhook-jobs/${encodeURIComponent(jobKey)}`));
      void loadJobOverview();
    } catch (error) {
      setJobMessage(error instanceof Error ? error.message : t("webhook.job-failed"));
    } finally {
      setCheckingJob(false);
    }
  }

  function startPreset(kind: "notify" | "shell"): void {
    setEditorOpen(true);
    setEditingId(null);
    setConfirmDelete(false);
    setFeedback(null);
    if (kind === "notify") {
      const eventMessageTemplate = "{{event.message}}";
      setDraft({
        ...emptyWebhookRoute(),
        kind: "mcp",
        target: "mcp:shell:admin-node-100:Notify",
        tool: "send_message",
        argumentsJson: JSON.stringify({ title: t("webhook.event"), message: eventMessageTemplate }, null, 2),
      });
      return;
    }
    setDraft({ ...emptyWebhookRoute(), kind: "shell", target: "shell:admin-node-100", approvalMode: "ask_before_write" });
  }

  async function copyEndpoint(routeID: string): Promise<void> {
    const endpoint = `${window.location.origin}/webhooks/v1/${routeID}`;
    try {
      await navigator.clipboard.writeText(endpoint);
      setFeedback({ ok: true, text: t("webhook.url-copied") });
    } catch {
      setFeedback({ ok: true, text: endpoint });
    }
  }

  const editingRoute = editingId ? routes.find((route) => route.id === editingId) : null;
  const resultEntries = job?.result ? visibleJobResult(job.result) : [];

  return (
    <>
      <header className="topbar"><div><h1>{t("nav.automation")}</h1></div><button className="button primary topbar-action" type="button" onClick={startCreate}>{t("webhook.create-automation")}</button></header>
      <div className="content-wrap">
        <section className="automation-intro card">
          <div className="automation-intro-copy"><h2>{t("webhook.intro-heading")}</h2><p>{t("webhook.intro")}</p></div>
          <div className="automation-flow" aria-label={t("webhook.flow")}><span>{t("webhook.flow-event")}</span><b>→</b><span>{t("webhook.flow-secret")}</span><b>→</b><span>{t("webhook.flow-action")}</span><b>→</b><span>{t("webhook.flow-result")}</span></div>
          <div className="automation-quick-actions"><button className="button secondary" type="button" onClick={() => startPreset("notify")}>{t("webhook.template-message")}</button><button className="button secondary" type="button" onClick={() => startPreset("shell")}>{t("webhook.template-command")}</button><button className="text-button" type="button" onClick={() => setShowHowItWorks((value) => !value)}>{showHowItWorks ? t("webhook.hide-help") : t("webhook.show-help")}</button></div>
          {showHowItWorks && <div className="automation-help"><p><strong>{t("webhook.address")}</strong> {t("webhook.url-help", { path: "/webhooks/v1/example" })}</p><p><strong>{t("webhook.secret")}</strong> {t("webhook.secret-help")}</p><p><strong>{t("webhook.action")}</strong> {t("webhook.action-help")}</p><p><strong>{t("webhook.see-result")}</strong> {t("webhook.result-help")}</p></div>}
        </section>

        <section className="intro automation-summary"><div><h2>{routes.length ? t("webhook.configured-count", { count: routes.length }) : t("webhook.empty")}</h2><p className="lede">{t("webhook.waiting-event")}</p></div><div className={`data-badge state-${loadState}`} role="status"><span className="state-dot" aria-hidden="true" />{loadState === "loading" ? t("instructions.loading") : stateLabel(loadState)}</div></section>

        {feedback && !editorOpen && loadState !== "error" && <div className={feedback.ok ? "state-panel card standalone-state" : "state-panel card standalone-state state-error"} role="status">{feedback?.text}</div>}

        {loadState === "loading" && <div className="state-panel card standalone-state" role="status"><span className="loader" aria-hidden="true" />{t("webhook.loading-routes")}</div>}
        {loadState === "error" && <div className="state-panel card standalone-state state-error" role="alert"><strong>{t("webhook.list-failed")}</strong><span>{feedback?.text}</span><button className="button secondary" type="button" onClick={() => void loadRoutes()}>{t("instructions.retry")}</button></div>}
        {loadState !== "loading" && loadState !== "error" && <section className={`webhook-layout ${editorOpen ? "editor-open" : "compact"}`}>
          <aside className="route-list card" aria-label={t("webhook.list")}>
            <div className="list-heading"><div><h3>{t("webhook.configured")}</h3></div><button className="text-button" type="button" onClick={startCreate}>{t("webhook.new")}</button></div>
            {routes.length === 0 && <div className="route-empty"><strong>{t("webhook.empty")}</strong><span>{t("webhook.empty-hint")}</span></div>}
            {routes.map((route) => { const latest = latestByRoute[route.id]; return <article className={`route-row automation-route-row ${editingId === route.id ? "selected" : ""}`} key={route.id}><div className="automation-route-main"><div className="automation-route-title"><strong>{route.id}</strong>{latest ? <span className={`automation-run-state state-${latest.status}`}>{webhookStatusLabel(latest.status)}</span> : <span className="automation-run-state state-never">{t("webhook.never-run-route")}</span>}</div><span>{webhookActionLabel(route.kind)} · {t("webhook.steps-count", { count: route.action_count })}</span><small>{route.target}</small>{latest && <small>{t("webhook.last-run", { time: formatWebhookTime(latest.created_at) })}{latest.error ? ` · ${latest.error}` : ""}</small>}</div><div className="automation-route-actions"><button className="text-button" type="button" onClick={() => void copyEndpoint(route.id)}>{t("webhook.copy-url")}</button><button className="text-button" type="button" aria-label={t("webhook.edit-route", { id: route.id })} onClick={() => startEdit(route)}>{t("webhook.edit")}</button></div></article>; })}
          </aside>

          {editorOpen && <section className="card route-editor" aria-labelledby="route-editor-title">
            <div className="card-heading"><div><h3 id="route-editor-title">{editingId ? t("webhook.edit-route", { id: editingId }) : t("webhook.new-automation")}</h3></div><span className="chip">{t("webhook.no-secret-after-save")}</span></div>
            {feedback && <div className={feedback.ok ? "form-message success-text" : "form-message warning-text"} role="status">{feedback?.text}</div>}
            <form className="route-form" onSubmit={(event) => { event.preventDefault(); void saveRoute(); }}>
              <div className="form-grid">
                <label>{t("webhook.short-name")}<input value={draft.id} disabled={editingId !== null} onChange={(event) => setDraft({ ...draft, id: event.target.value })} /></label>
                <label>{t("webhook.incoming-auth")}<select value={draft.authMode} onChange={(event) => setDraft({ ...draft, authMode: event.target.value as WebhookRouteDraft["authMode"] })}><option value="hmac">{t("webhook.hmac")}</option><option value="token">{t("webhook.secret-token")}</option></select></label>
                <label>{t("webhook.incoming-secret")}<input aria-label={t("webhook.incoming-secret")} type="password" autoComplete="new-password" value={draft.secret} onChange={(event) => setDraft({ ...draft, secret: event.target.value })} /><small>{t("webhook.secret-hint")}</small></label>
                {draft.authMode === "hmac" && <label>{t("webhook.signature-version")}<select value={draft.signatureVersion} onChange={(event) => setDraft({ ...draft, signatureVersion: event.target.value as WebhookRouteDraft["signatureVersion"] })}><option value="v2">v2</option><option value="v1">v1</option></select></label>}
                {draft.authMode === "hmac" && <label>{t("webhook.clock-skew")}<input type="number" min="1" value={draft.maxSkewSeconds} onChange={(event) => setDraft({ ...draft, maxSkewSeconds: event.target.value })} /></label>}
                <label>{t("webhook.choose-action")}<select value={draft.kind} onChange={(event) => { const kind = event.target.value as WebhookRouteDraft["kind"]; setDraft({ ...draft, kind, target: kind !== draft.kind ? "" : draft.target }); }}><option value="mcp">{t("webhook.invoke-mcp")}</option><option value="prompt">{t("webhook.invoke-ai")}</option><option value="shell">{t("webhook.run-fixed")}</option></select></label>
                <label>{t("webhook.target")}<input value={draft.target} onChange={(event) => setDraft({ ...draft, target: event.target.value })} placeholder={t("webhook.target-placeholder")} /></label>
                <label>{t("webhook.approval")}<select value={draft.approvalMode} onChange={(event) => setDraft({ ...draft, approvalMode: event.target.value as WebhookRouteDraft["approvalMode"] })}><option value="">{t("webhook.default-approval")}</option><option value="ask_before_write">{t("webhook.ask-before-write")}</option><option value="bounded_autonomous">{t("webhook.bounded")}</option></select></label>
              </div>
              {draft.kind === "shell" ? <div className="form-grid"><label>{t("callLog.command")}<input value={draft.command} onChange={(event) => setDraft({ ...draft, command: event.target.value })} /></label><label>{t("webhook.cwd")}<input value={draft.cwd} onChange={(event) => setDraft({ ...draft, cwd: event.target.value })} /></label></div> : <><div className="form-grid"><label>{t("webhook.tool")}<input value={draft.tool} onChange={(event) => setDraft({ ...draft, tool: event.target.value })} /></label>{draft.kind === "prompt" && <label>{t("webhook.prompt-argument")}<input value={draft.promptArg} onChange={(event) => setDraft({ ...draft, promptArg: event.target.value })} placeholder={t("webhook.prompt-example", { example: "message" })} /></label>}</div><label>{t("webhook.json-args")}<textarea className="short-textarea" value={draft.argumentsJson} onChange={(event) => setDraft({ ...draft, argumentsJson: event.target.value })} spellCheck="false" /></label>{draft.kind === "prompt" && <label>{t("webhook.message-template")}<textarea className="short-textarea" value={draft.prompt} onChange={(event) => setDraft({ ...draft, prompt: event.target.value })} /></label>}</>}
              <section className="action-builder" aria-label={t("webhook.sequence")}>
                <div className="card-heading"><div><h3>{t("webhook.next-steps")}</h3><p className="muted">{t("webhook.step-hint")}</p></div><button className="button secondary" type="button" onClick={() => setDraft({ ...draft, additionalActions: [...draft.additionalActions, emptyWebhookAction()] })}>{t("webhook.add-step")}</button></div>
                {draft.additionalActions.length === 0 && <p className="field-help">{t("webhook.no-next-steps")}</p>}
                {draft.additionalActions.map((action, index) => <article className="action-card" key={index}>
                  <div className="action-card-heading"><strong>{t("webhook.step", { step: index + 2 })}</strong><button className="text-button" type="button" onClick={() => setDraft({ ...draft, additionalActions: draft.additionalActions.filter((_, actionIndex) => actionIndex !== index) })}>{t("webhook.remove-step")}</button></div>
                  <div className="form-grid">
                    <label>{t("webhook.choose-action")}<select value={action.kind} onChange={(event) => { const next = event.target.value as WebhookActionDraft["kind"]; setDraft({ ...draft, additionalActions: draft.additionalActions.map((item, actionIndex) => actionIndex === index ? { ...item, kind: next } : item) }); }}><option value="mcp">{t("webhook.invoke-mcp")}</option><option value="prompt">{t("webhook.invoke-ai")}</option><option value="shell">{t("webhook.run-fixed")}</option></select></label>
                    <label>{t("webhook.delay")}<input type="number" min="0" step="0.1" value={action.delaySeconds} onChange={(event) => setDraft({ ...draft, additionalActions: draft.additionalActions.map((item, actionIndex) => actionIndex === index ? { ...item, delaySeconds: event.target.value } : item) })} /></label>
                    <label>{t("webhook.target")}<input value={action.target} onChange={(event) => setDraft({ ...draft, additionalActions: draft.additionalActions.map((item, actionIndex) => actionIndex === index ? { ...item, target: event.target.value } : item) })} placeholder={t("webhook.next-target-example", { example: "mcp:shell:...:Notify" })} /></label>
                    <label>{t("webhook.approval")}<select value={action.approvalMode} onChange={(event) => setDraft({ ...draft, additionalActions: draft.additionalActions.map((item, actionIndex) => actionIndex === index ? { ...item, approvalMode: event.target.value as WebhookActionDraft["approvalMode"] } : item) })}><option value="">{t("webhook.default-approval")}</option><option value="ask_before_write">{t("webhook.ask-before-write")}</option><option value="bounded_autonomous">{t("webhook.bounded")}</option></select></label>
                  </div>
                  {action.kind === "shell" ? <div className="form-grid"><label>{t("callLog.command")}<input value={action.command} onChange={(event) => setDraft({ ...draft, additionalActions: draft.additionalActions.map((item, actionIndex) => actionIndex === index ? { ...item, command: event.target.value } : item) })} /></label><label>{t("webhook.cwd")}<input value={action.cwd} onChange={(event) => setDraft({ ...draft, additionalActions: draft.additionalActions.map((item, actionIndex) => actionIndex === index ? { ...item, cwd: event.target.value } : item) })} /></label></div> : <><div className="form-grid"><label>{t("webhook.tool")}<input value={action.tool} onChange={(event) => setDraft({ ...draft, additionalActions: draft.additionalActions.map((item, actionIndex) => actionIndex === index ? { ...item, tool: event.target.value } : item) })} /></label>{action.kind === "prompt" && <label>{t("webhook.prompt-argument")}<input value={action.promptArg} onChange={(event) => setDraft({ ...draft, additionalActions: draft.additionalActions.map((item, actionIndex) => actionIndex === index ? { ...item, promptArg: event.target.value } : item) })} /></label>}</div><label>{t("webhook.json-args")}<textarea className="short-textarea" value={action.argumentsJson} onChange={(event) => setDraft({ ...draft, additionalActions: draft.additionalActions.map((item, actionIndex) => actionIndex === index ? { ...item, argumentsJson: event.target.value } : item) })} spellCheck="false" /></label>{action.kind === "prompt" && <label>{t("webhook.message-template")}<textarea className="short-textarea" value={action.prompt} onChange={(event) => setDraft({ ...draft, additionalActions: draft.additionalActions.map((item, actionIndex) => actionIndex === index ? { ...item, prompt: event.target.value } : item) })} /></label>}</>}
                </article>)}
              </section>
              <fieldset className="callback-fieldset"><legend>{t("webhook.callback")}</legend><div className="form-grid"><label>{t("webhook.callback-url")}<input type="url" value={draft.callbackUrl} onChange={(event) => setDraft({ ...draft, callbackUrl: event.target.value })} /></label><label>{t("webhook.callback-auth")}<select value={draft.callbackAuthMode} onChange={(event) => setDraft({ ...draft, callbackAuthMode: event.target.value as WebhookRouteDraft["callbackAuthMode"] })}><option value="none">{t("webhook.no-auth")}</option><option value="hmac">HMAC</option><option value="token">{t("webhook.bearer-token")}</option></select></label>{draft.callbackAuthMode !== "none" && <label>{t("webhook.callback-secret")}<input type="password" autoComplete="new-password" value={draft.callbackSecret} onChange={(event) => setDraft({ ...draft, callbackSecret: event.target.value })} /></label>}</div>{editingRoute?.callback_configured && <p className="field-help">{t("webhook.callback-warning")}</p>}</fieldset>
              <div className="route-actions"><button className="button secondary" type="button" onClick={() => { setEditorOpen(false); setEditingId(null); setConfirmDelete(false); setFeedback(null); }}>{t("nav.close")}</button><button className="button primary" type="submit" disabled={mutating}>{mutating ? t("profiles.saving") : editingId ? t("webhook.replace") : t("webhook.create")}</button>{editingId && <button className="button danger" type="button" onClick={() => setConfirmDelete(true)} disabled={mutating}>{t("webhook.delete")}</button>}</div>
            </form>
            {confirmDelete && editingId && <div className="delete-confirmation" role="alertdialog" aria-modal="true" aria-labelledby="delete-route-title" onKeyDown={(event) => { if (event.key === "Escape") setConfirmDelete(false); }}><strong id="delete-route-title">{t("webhook.delete-question", { id: editingId })}</strong><p>{t("webhook.delete-warning")}</p><div className="button-row"><button className="button secondary" type="button" onClick={() => setConfirmDelete(false)}>{t("secretForm.cancel")}</button><button className="button danger" type="button" autoFocus onClick={() => void deleteRoute()} disabled={mutating}>{t("webhook.confirm-delete")}</button></div></div>}
          </section>}

          <section className="card job-inspector" aria-labelledby="job-inspector-title">
            <div><h3 id="job-inspector-title">{t("webhook.recent-jobs")}</h3><p className="muted">{t("webhook.recent-hint")}</p></div>
            {recentJobs.length > 0 ? (
              <div className="automation-recent-jobs">
                {recentJobs.slice(0, 8).map((item) => (
                  <button
                    type="button"
                    className="automation-job-row"
                    key={item.job_id}
                    onClick={() => {
                      setJobId(item.job_id);
                      void inspectJob(item.job_id);
                    }}
                  >
                    <span className={`automation-run-state state-${item.status}`}>
                      {webhookStatusLabel(item.status)}
                    </span>
                    <span className="automation-job-content">
                      <span className="automation-job-heading">
                        <strong>{item.route_id}</strong>
                        <time dateTime={item.created_at}>{formatWebhookTime(item.created_at)}</time>
                      </span>
                      {item.error && <small className="automation-job-error">{item.error}</small>}
                    </span>
                  </button>
                ))}
              </div>
            ) : (
              <div className="route-empty">
                <strong>{t("webhook.no-jobs")}</strong>
                <span>{t("webhook.no-jobs-hint")}</span>
              </div>
            )}
            <details className="automation-job-lookup"><summary>{t("webhook.open-run")}</summary><form className="job-search" onSubmit={(event) => { event.preventDefault(); void inspectJob(); }}><label>{t("webhook.run-id")}<input value={jobId} onChange={(event) => setJobId(event.target.value)} /></label><button className="button secondary" type="submit" disabled={!jobId.trim() || checkingJob}>{checkingJob ? t("webhook.checking") : t("webhook.open")}</button></form></details>
            {jobMessage && <div className="state-panel state-error compact" role="alert"><strong>{t("webhook.job-error")}</strong><span>{jobMessage}</span><button className="button secondary" type="button" onClick={() => void inspectJob()}>{t("instructions.retry")}</button></div>}
            {job && <div className="job-result" role="status"><dl><div><dt>ID</dt><dd>{job.job_id}</dd></div><div><dt>{t("webhook.route")}</dt><dd>{job.route_id}</dd></div><div><dt>{t("serverDiagnostics.state")}</dt><dd>{webhookStatusLabel(job.status)}</dd></div>{job.created_at && <div><dt>{t("webhook.job-created")}</dt><dd>{formatUpdated(job.created_at)}</dd></div>}{job.started_at && <div><dt>{t("webhook.job-started")}</dt><dd>{formatUpdated(job.started_at)}</dd></div>}{job.completed_at && <div><dt>{t("webhook.job-done")}</dt><dd>{formatUpdated(job.completed_at)}</dd></div>}{job.callback_status && <div><dt>{t("webhook.callback-status")}</dt><dd>{job.callback_status}</dd></div>}{job.error && <div><dt>{t("format.error")}</dt><dd>{job.error}</dd></div>}</dl>{resultEntries.length > 0 && <div className="safe-result"><strong>{t("operations.result")}</strong><dl>{resultEntries.map(([key, value]) => <div key={key}><dt>{key}</dt><dd>{value}</dd></div>)}</dl></div>}</div>}
          </section>
        </section>}
      </div>
    </>
  );
}

function AuthScreen({ token }: { token: TokenResponse | null }) {
  const [rotating, setRotating] = useState(false);
  const [message, setMessage] = useState<string | null>(null);

  async function rotate(): Promise<void> {
    setRotating(true);
    setMessage(null);
    try {
      const result = await rotateOAuth();
      setMessage(result.restart_required ? t("authScreen.rotated-restart") : t("authScreen.rotated"));
    } catch (error) {
      setMessage(error instanceof Error ? error.message : t("authScreen.rotate-failed"));
    } finally {
      setRotating(false);
    }
  }

  return <><header className="topbar"><div><h1>{t("nav.connection")}</h1></div></header><div className="content-wrap"><section className="intro"><div><p className="lede">{t("authScreen.description")}</p></div></section><section className="card auth-card"><h2>{t("authScreen.issued-token")}</h2>{token ? <><p>{token.client_id || token.token_id}</p><textarea aria-label={t("authScreen.issued-token-label")} readOnly value={token.access_token} /><p className="muted">{t("authScreen.token-retained")}</p></> : <p>{t("authScreen.open-saved-token")}</p>}</section><section className="card auth-card"><h2>{t("authScreen.oauth-secret")}</h2><p className="muted">{t("authScreen.rotate-warning")}</p><button className="button primary" type="button" onClick={() => void rotate()} disabled={rotating}>{rotating ? t("raw.refreshing") : t("authScreen.rotate")}</button>{message && <p className="success-text" role="status">{message}</p>}</section></div></>;
}

function settingTitle(def: HubSettingDefinition): string {
  return copyOr(`settings.${def.key}.title`, def.title || def.key);
}

function CapabilitiesScreen() {
  const [items, setItems] = useState<VirtualMCP[]>([]);
  const [loadState, setLoadState] = useState<LoadState>("loading");
  const [message, setMessage] = useState<string | null>(null);
  const [changing, setChanging] = useState<string | null>(null);
  const [settingsSchema, setSettingsSchema] = useState<HubSettingDefinition[]>([]);
  const [settingsValues, setSettingsValues] = useState<Record<string, unknown>>({});
  const [settingsDraft, setSettingsDraft] = useState<Record<string, unknown>>({});
  const [settingsRevision, setSettingsRevision] = useState(0);
  const [savingSettings, setSavingSettings] = useState(false);
  const [showAdvanced, setShowAdvanced] = useState(false);
  const [settingsHistory, setSettingsHistory] = useState<SettingsRevision[]>([]);
  const [cleanupCandidates, setCleanupCandidates] = useState<CleanupCandidate[]>([]);
  const [tombstones, setTombstones] = useState<AgentTombstone[]>([]);
  const [maintenanceBusy, setMaintenanceBusy] = useState(false);
  const [diagnoseSnapshot, setDiagnoseSnapshot] = useState<Record<string, unknown> | null>(null);

  async function load(): Promise<void> {
    setLoadState("loading");
    setMessage(null);
    try {
      const [virtualMCPs, hubSettings, history, maintenance, deleted] = await Promise.all([getVirtualMCPs(), getHubSettings(), getSettingsHistory(), getRegistryMaintenance(), getAgentTombstones()]);
      setItems(virtualMCPs);
      const ordered = [...(hubSettings.schema.settings || [])].sort((a, b) => (a.order || 0) - (b.order || 0) || a.key.localeCompare(b.key));
      setSettingsSchema(ordered);
      setSettingsValues(hubSettings.settings);
      setSettingsDraft(hubSettings.settings);
      setSettingsRevision(hubSettings.revision);
      setSettingsHistory(history.history.slice().reverse());
      setCleanupCandidates(maintenance.candidates);
      setTombstones(deleted.slice().reverse());
      setLoadState("ready");
    } catch (error) {
      setLoadState("error");
      setMessage(error instanceof Error ? error.message : t("settingsUi.load-failed"));
    }
  }

  useEffect(() => { void load(); }, []);

  function normalizeSetting(def: HubSettingDefinition, value: unknown): unknown {
    if (def.type === "integer") {
      const number = Number(value);
      if (!Number.isInteger(number)) throw new Error(t("settingsUi.integer", { title: settingTitle(def) }));
      if (def.minimum !== undefined && number < def.minimum) throw new Error(t("settingsUi.minimum", { title: settingTitle(def), limit: def.minimum }));
      if (def.maximum !== undefined && number > def.maximum) throw new Error(t("settingsUi.maximum", { title: settingTitle(def), limit: def.maximum }));
      return number;
    }
    if (def.type === "boolean") return Boolean(value);
    if (def.type === "enum") {
      const text = String(value);
      if (def.options?.length && !def.options.includes(text)) throw new Error(t("settingsUi.bad-option", { title: settingTitle(def) }));
      return text;
    }
    if (def.type === "object") return value;
    return String(value ?? "");
  }

  async function saveSettings(): Promise<void> {
    const patch: Record<string, unknown> = {};
    try {
      for (const def of settingsSchema) {
        if (def.read_only) continue;
        const next = normalizeSetting(def, settingsDraft[def.key] ?? def.default);
        if (JSON.stringify(next) !== JSON.stringify(settingsValues[def.key] ?? def.default)) patch[def.key] = next;
      }
    } catch (error) {
      setMessage(error instanceof Error ? error.message : t("settingsUi.bad-value"));
      return;
    }
    if (Object.keys(patch).length === 0) { setMessage(t("settingsUi.no-changes")); return; }
    const dangerous = settingsSchema.filter((def) => def.dangerous && def.key in patch);
    if (dangerous.length && !window.confirm(t("settingsUi.danger-confirm", { settings: dangerous.map(settingTitle).join(", ") }))) return;
    setSavingSettings(true); setMessage(null);
    try {
      const saved = await setHubSettings(patch, settingsRevision);
      setSettingsValues(saved.settings);
      setSettingsDraft(saved.settings);
      setSettingsRevision(saved.revision);
      const restartRequired = settingsSchema.filter((def) => def.restart_required && def.key in patch);
      setMessage(restartRequired.length ? t("settingsUi.saved-restart", { settings: restartRequired.map(settingTitle).join(", ") }) : t("settingsUi.saved"));
    } catch (error) {
      setMessage(error instanceof ApiError && error.status === 409
        ? t("settingsUi.conflict")
        : error instanceof Error ? error.message : t("settingsUi.save-failed"));
    } finally { setSavingSettings(false); }
  }

  function settingControl(def: HubSettingDefinition) {
    const value = settingsDraft[def.key] ?? def.default;
    const disabled = savingSettings || def.read_only;
    if (def.type === "boolean") return <input type="checkbox" checked={Boolean(value)} disabled={disabled} onChange={(event) => setSettingsDraft((current) => ({ ...current, [def.key]: event.target.checked }))} />;
    if (def.type === "enum") return <select value={String(value ?? "")} disabled={disabled} onChange={(event) => setSettingsDraft((current) => ({ ...current, [def.key]: event.target.value }))}>{(def.options || []).map((option) => <option key={option} value={option}>{option}</option>)}</select>;
    if (def.type === "integer") return <input type="number" min={def.minimum} max={def.maximum} value={Number(value ?? def.default)} disabled={disabled} onChange={(event) => setSettingsDraft((current) => ({ ...current, [def.key]: event.target.valueAsNumber }))} />;
    if (def.type === "object") return <textarea aria-label={settingTitle(def)} rows={4} value={JSON.stringify(value ?? def.default, null, 2) ?? ""} readOnly disabled={disabled} style={{ width: "100%", fontFamily: "monospace", resize: "vertical" }} />;
    return <input type={def.secret ? "password" : "text"} value={String(value ?? "")} disabled={disabled} onChange={(event) => setSettingsDraft((current) => ({ ...current, [def.key]: event.target.value }))} />;
  }

  const categories = Array.from(new Set(settingsSchema.filter((item) => showAdvanced || !item.advanced).map((item) => item.category)));

  async function refreshDiagnose(): Promise<void> {
    setMaintenanceBusy(true); setMessage(null);
    try { setDiagnoseSnapshot(await getHubDiagnose()); }
    catch (error) { setMessage(error instanceof Error ? error.message : t("settingsUi.check-failed")); }
    finally { setMaintenanceBusy(false); }
  }
  async function scheduleHandover(): Promise<void> {
    if (!window.confirm(t("settingsUi.restart-confirm"))) return;
    setMaintenanceBusy(true); setMessage(null);
    try { await startHubHandover(); setMessage(t("settingsUi.restart-scheduled")); }
    catch (error) { setMessage(error instanceof Error ? error.message : t("settingsUi.restart-failed")); }
    finally { setMaintenanceBusy(false); }
  }

  async function rollbackRevision(revision: number): Promise<void> {
    if (!window.confirm(t("settingsUi.restore-confirm", { revision: String(revision) }))) return;
    setMaintenanceBusy(true); setMessage(null);
    try { const settings = await rollbackHubSettings(revision, settingsRevision); setSettingsValues(settings); setSettingsDraft(settings); await load(); setMessage(t("settingsUi.restored", { revision: String(revision) })); }
    catch (error) { setMessage(error instanceof ApiError && error.status === 409 ? t("settingsUi.rollback-conflict") : error instanceof Error ? error.message : t("settingsUi.rollback-failed")); }
    finally { setMaintenanceBusy(false); }
  }

  async function cleanupNow(): Promise<void> {
    const eligible = cleanupCandidates.filter((item) => item.eligible);
    if (!eligible.length) { setMessage(t("settingsUi.nothing-eligible")); return; }
    if (!window.confirm(t("settingsUi.remove-confirm", { count: eligible.length }))) return;
    setMaintenanceBusy(true); setMessage(null);
    try { const removed = await runRegistryCleanup(); await load(); setMessage(t("settingsUi.removed", { count: removed.length })); }
    catch (error) { setMessage(error instanceof Error ? error.message : t("settingsUi.cleanup-failed")); }
    finally { setMaintenanceBusy(false); }
  }

  async function updateCleanupPolicy(item: CleanupCandidate, patch: Partial<CleanupCandidate["policy"]>): Promise<void> {
    setMaintenanceBusy(true); setMessage(null);
    try { await setAgentCleanupPolicy(item.agent_id, patch); await load(); setMessage(t("settingsUi.saved-policy", { id: item.agent_id })); }
    catch (error) { setMessage(error instanceof Error ? error.message : t("settingsUi.policy-failed")); }
    finally { setMaintenanceBusy(false); }
  }

  async function toggle(item: VirtualMCP): Promise<void> {
    if (changing) return;
    setChanging(item.id); setMessage(null);
    try {
      await setVirtualMCP(item.id, !item.enabled);
      setItems((current) => current.map((entry) => entry.id === item.id ? { ...entry, enabled: !entry.enabled } : entry));
    } catch (error) { setMessage(error instanceof Error ? error.message : t("settingsUi.virtual-change-failed")); }
    finally { setChanging(null); }
  }

  return <><header className="topbar"><div><h1>{t("settingsUi.heading")}</h1></div><button className="button secondary topbar-action" type="button" onClick={() => void load()}>{t("settingsUi.refresh")}</button></header><div className="content-wrap"><section className="intro"><div><p className="lede">{t("settingsUi.intro")}</p></div><div className={`data-badge state-${loadState}`} role="status"><span className="state-dot" aria-hidden="true" />{stateLabel(loadState)}</div></section>
  <CapabilityPreferences value={settingsDraft.preferred_slots} disabled={savingSettings || loadState !== "ready"} onChange={(value) => setSettingsDraft(current => ({ ...current, preferred_slots: value }))} />
  <section className="card auth-card"><div className="card-heading"><div><h3>{t("settingsUi.hub-settings")}</h3></div><label className="muted"><input type="checkbox" checked={showAdvanced} onChange={(event) => setShowAdvanced(event.target.checked)} /> {t("settingsUi.advanced")}</label></div>
    {categories.map((category) => <div key={category} style={{marginTop:18}}><h4>{copyOr(`settingsUi.category.${category}`, category)}</h4>{settingsSchema.filter((def) => def.category === category && (showAdvanced || !def.advanced)).map((def) => <div key={def.key} className="client-row" style={{alignItems:"center"}}><div style={{minWidth:0}}><strong>{settingTitle(def)}</strong><span>{copyOr(`settings.${def.key}.description`, def.description ?? "")}</span><span className="muted">{def.key}{def.unit ? ` · ${copyOr(`settingsUi.unit.${def.unit}`, def.unit)}` : ""}{def.restart_required ? ` · ${t("settingsUi.restart-required")}` : ""}{def.dangerous ? ` · ${t("settingsUi.dangerous")}` : ""}{def.read_only ? ` · ${t("settingsUi.read-only")}` : ""}</span></div><div style={{minWidth:180}}>{settingControl(def)}</div></div>)}</div>)}
    <button className="button primary" type="button" onClick={() => void saveSettings()} disabled={savingSettings}>{savingSettings ? t("profiles.saving") : t("settingsUi.save")}</button>
  </section>
  <section className="card auth-card"><div className="card-heading"><div><h3>{t("settingsUi.cleanup")}</h3></div><button className="button danger" type="button" disabled={maintenanceBusy || !cleanupCandidates.some((item) => item.eligible)} onClick={() => void cleanupNow()}>{t("settingsUi.remove-eligible")}</button></div>
    {cleanupCandidates.length === 0 ? <p className="muted">{t("settingsUi.no-cleanup")}</p> : cleanupCandidates.map((item) => <div className="client-row" key={item.agent_id}><div><strong>{item.name || item.agent_id}</strong><span>{item.agent_id} · {t("settingsUi.offline-duration", { days: item.age_days, retention: item.retention_days })} · {copyOr(`settingsUi.reason.${item.reason}`, item.reason)}</span></div><div><label><input type="checkbox" checked={Boolean(item.policy?.protected)} disabled={maintenanceBusy} onChange={(event) => void updateCleanupPolicy(item, { protected: event.target.checked })} /> {t("settingsUi.protected")}</label><label><input type="checkbox" checked={Boolean(item.policy?.never_delete)} disabled={maintenanceBusy} onChange={(event) => void updateCleanupPolicy(item, { never_delete: event.target.checked })} /> {t("settingsUi.never-delete")}</label></div></div>)}
  </section>
  <section className="card auth-card"><div className="card-heading"><div><h3>{t("settingsUi.history")}</h3></div></div>
    {settingsHistory.length === 0 ? <p className="muted">{t("settingsUi.empty-history")}</p> : settingsHistory.slice(0, 20).map((revision) => <div className="client-row" key={revision.revision}><div><strong>{t("settingsUi.revision-label", { revision: String(revision.revision) })}</strong><span>{formatUpdated(revision.time)} · {revision.actor} · {revision.source}</span></div><button className="button secondary" type="button" disabled={maintenanceBusy} onClick={() => void rollbackRevision(revision.revision)}>{t("settingsUi.restore-revision")}</button></div>)}
  </section>
  <section className="card auth-card"><div className="card-heading"><div><h3>{t("settingsUi.removed-history")}</h3></div></div>{tombstones.length === 0 ? <p className="muted">{t("settingsUi.none-removed")}</p> : tombstones.slice(0,20).map((item) => <div className="client-row" key={`${item.agent_id}-${item.deleted_at}`}><div><strong>{item.name || item.agent_id}</strong><span>{item.agent_id} · {copyOr(`settingsUi.reason.${item.delete_reason}`, item.delete_reason)} · {t("settingsUi.removed-at", { time: new Date(item.deleted_at * 1000).toLocaleString(locale()) })}</span></div></div>)}</section>
  <section className="card auth-card"><div className="card-heading"><div><h3>{t("settingsUi.maintenance")}</h3></div><div><button className="button secondary" type="button" disabled={maintenanceBusy} onClick={() => void refreshDiagnose()}>{t("settingsUi.check")}</button> <button className="button primary" type="button" disabled={maintenanceBusy} onClick={() => void scheduleHandover()}>{t("settingsUi.handover")}</button></div></div>{diagnoseSnapshot ? <pre style={{maxHeight:360,overflow:"auto"}}>{JSON.stringify(diagnoseSnapshot,null,2)}</pre> : <p className="muted">{t("settingsUi.check-hint")}</p>}</section>
  {message && <div className="state-panel state-error card standalone-state" role="alert">{message}</div>}{loadState === "loading" ? <div className="state-panel card standalone-state" role="status"><span className="loader" aria-hidden="true" />{t("settingsUi.loading")}</div> : <section className="clients-grid"><div className="card client-inventory"><div className="card-heading"><div><h3>{t("settingsUi.mcp")}</h3></div></div><div className="client-list">{items.map((item) => <article className="client-row" key={item.id}><div><strong>{item.name}</strong><span>{item.enabled ? t("settingsUi.enabled") : t("settingsUi.disabled")}</span></div><dl><div><dt>MCP</dt><dd><code>{item.mcp_path}</code></dd></div><div><dt>{t("settingsUi.custom-gpt-url")}</dt><dd><code>{item.actions_path}</code></dd></div></dl><button className={item.enabled ? "button danger" : "button primary"} type="button" onClick={() => void toggle(item)} disabled={changing !== null}>{changing === item.id ? t("profiles.saving") : item.enabled ? t("settingsUi.disable") : t("settingsUi.enable")}</button></article>)}</div></div><aside className="card client-controls"><h3>{t("settingsUi.before-sharing")}</h3><p className="muted">{t("settingsUi.access-hint")}</p></aside></section>}</div></>;
}

export default function App({ consent }: { consent?: ConsentScreenProps } = {}) {
  usePanelLanguage();
  const [menuOpen, setMenuOpen] = useState(false);
  const [issuedToken, setIssuedToken] = useState<TokenResponse | null>(null);
  const [view, setView] = useState<View>(viewFromHash);
  const [routeHash, setRouteHash] = useState(() => window.location.hash);
  const menuButtonRef = useRef<HTMLButtonElement>(null);
  const sidebarRef = useRef<HTMLElement>(null);
  const contextNavRef = useRef<HTMLElement>(null);

  useEffect(() => {
    const onHashChange = () => {
      setView(viewFromHash());
      setRouteHash(window.location.hash);
      setMenuOpen(false);
    };
    onHashChange();
    window.addEventListener("hashchange", onHashChange);
    window.addEventListener("popstate", onHashChange);
    return () => { window.removeEventListener("hashchange", onHashChange); window.removeEventListener("popstate", onHashChange); };
  }, []);

  useEffect(() => {
    contextNavRef.current?.querySelector<HTMLElement>('[aria-current="page"]')?.scrollIntoView?.({ block: "nearest", inline: "nearest" });
  }, [view]);

  useEffect(() => {
    if (!menuOpen) return;
    const sidebar = sidebarRef.current;
    const previousOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    const controls = () => Array.from(sidebar?.querySelectorAll<HTMLElement>("a[href], button:not([disabled]), select:not([disabled]), summary") ?? [])
      .filter((element) => !element.closest("details:not([open])") || element.tagName === "SUMMARY");
    const selected = sidebar?.querySelector<HTMLElement>('.v2-nav-link[aria-current="page"]');
    (selected ?? controls()[0])?.focus();
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.preventDefault();
        setMenuOpen(false);
        menuButtonRef.current?.focus();
      } else if (event.key === "Tab") {
        const focusable = controls();
        const first = focusable[0];
        const last = focusable[focusable.length - 1];
        if (event.shiftKey && (document.activeElement === first || !sidebar?.contains(document.activeElement))) {
          event.preventDefault(); last?.focus();
        } else if (!event.shiftKey && (document.activeElement === last || !sidebar?.contains(document.activeElement))) {
          event.preventDefault(); first?.focus();
        }
      }
    };
    const onResize = () => { if (window.innerWidth > 700) setMenuOpen(false); };
    document.addEventListener("keydown", onKeyDown);
    window.addEventListener("resize", onResize);
    return () => { document.body.style.overflow = previousOverflow; document.removeEventListener("keydown", onKeyDown); window.removeEventListener("resize", onResize); };
  }, [menuOpen]);

  const closeMenu = () => { setMenuOpen(false); menuButtonRef.current?.focus(); };
  const activeSection = primaryNavigation.find((section) => section.views.includes(view)) ?? (settingsSection.views.includes(view) ? settingsSection : undefined);
  const contextLinks = activeSection ? contextualNavigation[activeSection.id] ?? [] : [];
  const rareLink = contextLinks.find((item) => item.rare && item.id === view);
  const contextLink = (item: ContextLink) => <a key={item.id} href={`#${item.id}`} className={view === item.id ? "active" : ""} aria-current={view === item.id ? "page" : undefined} onClick={(event) => { event.preventDefault(); navigate(item.id); }}>{item.label}</a>;
  const navigate = (next: View) => {
    if (menuOpen) closeMenu();
    const href = `#${next}`;
    if (window.location.hash !== href) window.history.pushState(null, "", href);
    setView(next);
    setRouteHash(href);
  };

  // The OAuth host must supply its verified session and transaction callbacks.
  // The admin API in this source bundle does not expose a consent transaction.
  if (view === "consent") {
    if (consent) return <ConsentScreen {...consent} />;
    return <div className="v2-consent-unavailable"><LanguagePicker /><section className="v2-card"><h1>{t("nav.oauth-consent")}</h1><p role="status">{t("nav.no-connection-request-is-available")}</p><p>{t("nav.start-the-connection-from-the")}</p><a className="v2-button v2-primary" href="#clients">{t("nav.go-to-connections")}</a></section></div>;
  }

  return (
    <div className="app-shell v2-shell">
      <a className="v2-skip-link" href="#v2-main" onClick={(event) => { event.preventDefault(); document.getElementById("v2-main")?.focus(); }}>{t("nav.skip-to-content")}</a>
      <header className="v2-mobile-bar"><span className="v2-brand">BezHands</span><button ref={menuButtonRef} className="v2-icon-button" type="button" aria-label={menuOpen ? t("nav.close-menu") : t("nav.open-menu")} aria-expanded={menuOpen} aria-controls="v2-sidebar" onClick={() => setMenuOpen((open) => !open)}>{menuOpen ? "×" : "☰"}</button></header>
      {menuOpen && <button className="v2-menu-backdrop" type="button" aria-label={t("nav.close-navigation")} onClick={closeMenu} />}
      <aside ref={sidebarRef} className={`v2-sidebar ${menuOpen ? "is-open" : ""}`} id="v2-sidebar" role={menuOpen ? "dialog" : undefined} aria-modal={menuOpen ? true : undefined} aria-label={menuOpen ? t("nav.navigation") : undefined}>
        <button className="v2-drawer-close v2-text-button" type="button" aria-label={t("nav.close-navigation-panel")} onClick={closeMenu}>{t("nav.close")}</button>
        <div className="v2-brand"><span className="v2-brand-mark" aria-hidden="true">B</span><span>BezHands</span></div>
        <nav className="v2-primary-nav" aria-label={t("nav.main-navigation")}>
          {primaryNavigation.map((item) => {
            const active = item.views.includes(view);
            return <a className={`v2-nav-link ${active ? "active" : ""}`} href={`#${item.target}`} aria-current={active ? "page" : undefined} key={item.id} onClick={(event) => { event.preventDefault(); navigate(item.target); }}><NavigationIcon name={item.id} /><span>{item.label}</span></a>;
          })}
        </nav>
        <div className="v2-sidebar-footer">
          <LanguagePicker />
          <a className={`v2-nav-link ${settingsSection.views.includes(view) ? "active" : ""}`} aria-current={settingsSection.views.includes(view) ? "page" : undefined} href="#capabilities" onClick={(event) => { event.preventDefault(); navigate("capabilities"); }}><NavigationIcon name="settings" />{t("nav.settings")}</a>
          <details className="v2-utilities"><summary>{t("nav.extras")}</summary>
            <a href="/cloudos/">{t("nav.cloudos-optional")}</a><a href="/admin/logout">{t("nav.sign-out")}</a>
          </details>
        </div>
      </aside>
      <main className="v2-main" id="v2-main" tabIndex={-1} inert={menuOpen}>
        {contextLinks.length > 1 && <nav ref={contextNavRef} className="v2-context-nav" aria-label={t("nav.sections", { v0: activeSection?.label ?? t("nav.section") })}>
          {contextLinks.filter((item) => !item.rare).map(contextLink)}
          {contextLinks.some((item) => item.rare) && <details className="v2-context-more" key={view}><summary className={rareLink ? "active" : ""}>{rareLink ? t("nav.more", { v0: rareLink.label }) : t("nav.more-2")}</summary><div>{contextLinks.filter((item) => item.rare).map(contextLink)}</div></details>}
        </nav>}
        {view === "secrets" ? <SecretsScreen /> : view === "overview" ? <OverviewV2Screen /> : view === "system" ? <OverviewScreen /> : view === "activity" ? <ActivityScreen key="timeline" mode="timeline" /> : view === "calls" ? <CallsScreen /> : view === "requests" ? <ActivityScreen key="requests" mode="requests" /> : view === "console" ? <ConsoleScreen /> : view === "audit" ? <AuditScreen /> : view === "raw" ? <RawScreen /> : view === "tools" ? <ToolsScreen /> : view === "resources" ? <ResourcesScreen /> : view === "agents" ? <MachinesScreen /> : view === "agents-legacy" ? <AgentsScreen /> : view === "jobs" ? <JobsScreen key={routeHash} /> : view === "mcpmanage" ? <McpManageScreen /> : view === "proxyroute" ? <ProxyRouteScreen load={loadProxyRoute} save={saveProxyRoute} action={actOnProxyRoute} /> : view === "security" ? <SecurityScreen /> : view === "operations" ? <AccessOperations /> : view === "instructions" ? <InstructionsScreen /> : view === "profiles" ? <ProfilesScreen /> : view === "bootstrap" ? <BootstrapLinks /> : view === "clients" ? <ConnectionsScreen /> : view === "client-tools" ? <ClientsScreen token={issuedToken} setToken={setIssuedToken} /> : view === "webhooks" ? <WebhooksScreen /> : view === "capabilities" ? <CapabilitiesScreen /> : <AuthScreen token={issuedToken} />}
      </main>
    </div>
  );
}
