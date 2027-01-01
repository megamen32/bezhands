import { CopyError, number, t } from "./i18n";
import { useEffect, useRef, useState } from "react";
import {
  ApiError, getAccessInventory, getAccessProfile, getAccessProfiles, getClients,
  getProfileToolCatalog, putAccessProfile,
  type AccessMode, type AccessProfile, type ClientInventoryItem, type ExternalWorkspaceRef, type ProfileToolCatalog,
} from "./api";
import { connectionInventory, type ConnectionMachine } from "./connectionData";
import { logicalConnections } from "./connections";
import { ProfileToolTree, type Kind } from "./ProfileToolTree";
import { machineSources } from "./profileToolTreeModel";
import { changeAccess, changeMachineAccess, changeSelection, rootSelection } from "./profileToolSelection";
import {
  copyProfile, emptyWorkspace, isReadyProfile, newProfile, profileRootChips,
  profileToolSources, readyProfiles, setFolderAclEnabled, supportsProfileRootTools,
} from "./profileEditorModel";
import "./ProfilesScreen.css";

type State = "loading" | "ready" | "empty" | "error" | "stale" | "reloading";

const splitList = (value: string) => value.split(",").map((item) => item.trim()).filter(Boolean);
const splitRoots = (value: string) => value.split("\n").map((item) => item.trim()).filter(Boolean);
const errorMessage = (error: unknown, fallback: string) => error instanceof CopyError ? t(error.key) : error instanceof Error ? error.message : fallback;

/** Keep delimiters while typing; the policy still receives parsed values. */
function ListField({ label, values, lines = false, onChange }: { label: string; values: string[]; lines?: boolean; onChange: (values: string[]) => void }) {
  const [text, setText] = useState<string | null>(null);
  return <label>{label}<textarea rows={lines ? 3 : 2} value={text ?? values.join(lines ? "\n" : ", ")}
    onChange={(event) => { setText(event.target.value); onChange((lines ? splitRoots : splitList)(event.target.value)); }}
    onBlur={() => setText(null)} /></label>;
}

function ProfileEditor({ draft, saved, creating, state, message, saveConfirmed, saving, catalog, catalogError, machines, clients, onChange, onSave, onReload, onCopy, onCancel, onReloadCatalog }: {
  draft: AccessProfile;
  saved: AccessProfile | null;
  creating: boolean;
  state: State;
  message: string | null;
  saveConfirmed: boolean;
  saving: boolean;
  catalog: ProfileToolCatalog | null;
  catalogError: boolean;
  machines: ConnectionMachine[];
  clients: ClientInventoryItem[] | null;
  onChange: (profile: AccessProfile) => void;
  onSave: () => void;
  onReload: () => void;
  onCopy: () => void;
  onCancel: () => void;
  onReloadCatalog: () => void;
}) {
  const [treeError, setTreeError] = useState<string | null>(null);
  const [rulesText, setRulesText] = useState(() => draft.tool_rules === undefined ? "" : JSON.stringify(draft.tool_rules, null, 2));
  const [rulesError, setRulesError] = useState<string | null>(null);
  const builtin = !creating && isReadyProfile(draft.id);
  const stale = state === "stale" || state === "reloading";
  const disabled = builtin || saving || stale;
  const dirty = saved === null || JSON.stringify(draft) !== JSON.stringify(saved);
  const validId = Boolean(draft.id.trim()) && !(!saved && isReadyProfile(draft.id.trim()));
  const canSave = validId && Boolean(draft.name.trim()) && dirty && !disabled && !rulesError;
  const rootSupported = supportsProfileRootTools(draft, catalog);
  const root = rootSelection(draft.root_tools, catalog?.default_root_tools ?? [], catalog?.eligible_default_root_tools ?? []);
  const sources = catalog ? profileToolSources(draft, catalog, machines) : [];
  const hub = sources.find((source) => source.target === "hub");
  const treeSources = sources.filter((source) => source.target !== "hub");
  const rootChips = profileRootChips(draft, catalog);
  const using = clients === null ? null : logicalConnections(clients).filter((client) =>
    client.registered && client.profile_id === draft.id && !client.revoked_at && !["revoked", "expired"].includes(client.status),
  );

  function changeTool(target: string, tool: string | null, kind: Kind, checked: boolean): void {
    if (disabled || !catalog || (kind === "root" && !rootSupported)) return;
    const tools = catalog.sources.find((source) => source.target === target)?.tools.map((item) => item.name) ?? [];
    setTreeError(null);
    try {
      onChange(kind === "root" ? { ...draft, root_tools: changeSelection(root, target, tools, tool, checked) }
        : changeAccess(draft, target, tool, checked, tools));
    } catch (error) { setTreeError(errorMessage(error, t("profiles.change-access-failed"))); }
  }

  function changeMachine(machineId: string, checked: boolean): void {
    if (disabled || !catalog || catalog.truncated) return;
    setTreeError(null);
    try {
      onChange(changeMachineAccess(draft, machineSources(treeSources, machineId).map((source) => ({
        target: source.target, tools: source.tools.map((tool) => tool.name),
      })), checked));
    } catch (error) { setTreeError(errorMessage(error, t("profiles.change-machine-failed"))); }
  }

  function updateWorkspace(index: number, field: keyof ExternalWorkspaceRef, value: string): void {
    onChange({ ...draft, external_workspace_refs: draft.external_workspace_refs.map((item, current) => current === index ? { ...item, [field]: value } : item) });
  }

  function changeRules(value: string): void {
    setRulesText(value);
    try {
      const next = { ...draft };
      if (value.trim()) next.tool_rules = JSON.parse(value) as unknown;
      else delete next.tool_rules;
      onChange(next);
      setRulesError(null);
    } catch { setRulesError(t("profiles.invalid-rules")); }
  }

  return <form className="p2-editor" aria-label={t("profiles.editor")} onSubmit={(event) => { event.preventDefault(); if (canSave) onSave(); }}>
    <section className="p2-card p2-profile-heading">
      <div className="p2-heading-row">
        <div><h2>{creating ? t("profiles.new") : draft.name || draft.id}</h2><span className="p2-muted">{builtin ? t("profiles.preset") : dirty ? t("profiles.dirty") : t("profiles.saved")}</span></div>
        <div className="p2-actions">
          {builtin ? <button className="v2-button v2-primary" type="button" onClick={onCopy} disabled={saving}>{t("profiles.copy")}</button>
            : <button className="v2-button v2-primary" type="submit" disabled={!canSave}>{saving ? t("profiles.saving") : creating ? t("profiles.create") : t("security.save-preset")}</button>}
          {creating && <button className="v2-text-button" type="button" onClick={onCancel} disabled={saving}>{t("secretForm.cancel")}</button>}
        </div>
      </div>
      {stale && <div className="p2-callout" role="alert"><strong>{t("profiles.stale")}</strong><span>{t("profiles.stale-warning")}</span>{message && <span>{message}</span>}<button className="v2-text-button" type="button" disabled={state === "reloading"} onClick={onReload}>{state === "reloading" ? t("secrets.loading") : t("profiles.reload-latest")}</button></div>}
      {message && !stale && <p className={saveConfirmed ? "p2-success" : "p2-error"} role={saveConfirmed ? "status" : "alert"}>{message}</p>}
      <fieldset disabled={disabled} className="p2-identity">
        <label>{t("profiles.name")}<input value={draft.name} required onChange={(event) => onChange({ ...draft, name: event.target.value })} /></label>
        {creating && <label>{t("profiles.id")}<input value={draft.id} required onChange={(event) => onChange({ ...draft, id: event.target.value })} /></label>}
        <label>{t("profiles.mode")}<select value={draft.access_mode} onChange={(event) => onChange({ ...draft, access_mode: event.target.value as AccessMode })}><option value="readonly">{t("profiles.preset-readonly")}</option><option value="full">{t("profiles.full-access")}</option></select></label>
      </fieldset>
      {!saved && draft.id && isReadyProfile(draft.id.trim()) && <p className="p2-error" role="alert">{t("profiles.reserved-id")}</p>}
      <div className="p2-usage"><span className="p2-muted">{t("profiles.used-by")}</span>{using === null ? <span className="p2-muted">{t("profiles.no-data")}</span> : using.length ? using.map((client) => <a className="p2-client-chip" key={client.id} href="#clients" title={client.client_id}>{client.label}</a>) : <span className="p2-muted">{t("profiles.no-connections")}</span>}</div>
      <div className="p2-root-preview"><h3>{t("profiles.root-preview")}{rootSupported && rootChips.length > 0 ? ` · ${number(rootChips.length)}` : ""}</h3>
        {rootSupported && <label>{t("profiles.root-tools")}<select aria-label={t("profiles.root-mode")} disabled={disabled || !catalog} value={draft.root_tools == null ? "inherit" : draft.root_tools.length === 0 ? "empty" : "explicit"} onChange={(event) => onChange({ ...draft, root_tools: event.target.value === "inherit" ? null : event.target.value === "empty" ? [] : [...root] })}><option value="inherit">{t("profiles.inherit")}</option><option value="explicit">{t("profiles.explicit")}</option><option value="empty">{t("profiles.empty-list")}</option></select></label>}
        {!rootSupported || (!catalog && draft.root_tools == null) ? <span className="p2-muted">{t("profiles.no-data")}</span>
          : rootChips.length ? <div className="p2-chip-list">{rootChips.map((chip) => <code key={chip.key} className={`p2-root-chip ${chip.allowed === false ? "is-denied" : ""}`} title={chip.allowed === false ? t("profiles.chip-denied", { tool: chip.key }) : chip.key}>{chip.label}</code>)}</div>
            : <span className="p2-muted">{t("profiles.nothing-selected")}</span>}
      </div>
    </section>
    <section className="p2-card p2-hub-tools" aria-label={t("profiles.hub-tools")}>
      <h3>BezHands <span>{t("profiles.hub-tool-hint")}{rootSupported ? " " + t("profiles.root-hint") : ""}</span></h3>
      {hub?.tools.length ? <div className="p2-chip-list">{hub.tools.map((tool) => <span className={`p2-tool-chip ${tool.allowed ? "is-allowed" : ""}`} key={tool.name}>
        <button type="button" aria-label={t("profiles.hub-access", { tool: `hub/${tool.name}` })} aria-pressed={tool.allowed} disabled={disabled} onClick={() => changeTool("hub", tool.name, "allowed", !tool.allowed)}>{tool.name}</button>
        {rootSupported && <button type="button" className={`p2-star ${tool.root ? "is-root" : ""}`} aria-label={t("profiles.hub-root", { tool: `hub/${tool.name}` })} aria-pressed={tool.root} disabled={disabled} onClick={() => changeTool("hub", tool.name, "root", !tool.root)}>★</button>}
      </span>)}</div> : <span className="p2-muted">{catalog || catalogError ? t("profiles.no-data") : t("profiles.loading-tools")}</span>}
    </section>
    {treeError && <p className="p2-callout p2-error" role="alert">{treeError}</p>}
    {catalogError ? <section className="p2-card p2-callout" role="status"><span>{t("profiles.catalog-error")}</span><button className="v2-text-button" type="button" onClick={onReloadCatalog}>{t("profiles.retry-catalog")}</button></section>
      : catalog ? <section className="p2-card p2-tree-card" aria-label={t("profiles.catalog-section")}>
        {catalog.truncated && <p className="p2-catalog-warning">{t("profiles.catalog-incomplete")}</p>}
        <ProfileToolTree sources={treeSources} rootSupported={rootSupported} disabled={disabled} catalogComplete={!catalog.truncated} onMachine={changeMachine}
          onSource={(target, kind, checked) => changeTool(target, null, kind, checked)}
          onTool={(target, tool, kind, checked) => changeTool(target, tool, kind, checked)} />
      </section> : <section className="p2-card" role="status">{t("profiles.loading-catalog")}</section>}
    <details className="p2-card p2-advanced"><summary>{t("profiles.advanced")}</summary>
      <fieldset disabled={disabled}>
        {!creating && <label>{t("profiles.id")}<input value={draft.id} disabled /></label>}
        <ListField label={t("profiles.allowed-targets")} values={draft.allowed_targets} onChange={(values) => onChange({ ...draft, allowed_targets: values })} />
        <ListField label={t("profiles.allowed-tools")} values={draft.allowed_tools} onChange={(values) => onChange({ ...draft, allowed_tools: values })} />
        <label>{t("profiles.instructions")}<input value={draft.instruction_set_id ?? "default"} onChange={(event) => onChange({ ...draft, instruction_set_id: event.target.value })} /></label>
        <label>{t("profiles.execution")}<select value={draft.access_mode === "readonly" ? "read_only" : draft.approval_mode ?? "bounded_autonomous"} disabled={draft.access_mode === "readonly"} onChange={(event) => onChange({ ...draft, approval_mode: event.target.value })}><option value="unrestricted">{t("profiles.unrestricted")}</option><option value="read_only">{t("profiles.preset-readonly")}</option><option value="ask_before_write">{t("profiles.confirm-changes")}</option><option value="bounded_autonomous">{t("profiles.bounded-autonomy")}</option></select></label>
        <label>{t("profiles.argument-rules")}<textarea rows={5} value={rulesText} aria-invalid={Boolean(rulesError)} aria-describedby={rulesError ? "profile-rules-error" : undefined} onChange={(event) => changeRules(event.target.value)} /></label>
        {rulesError && <p id="profile-rules-error" className="p2-error" role="alert">{rulesError}</p>}
        <fieldset className="p2-folders"><legend>{t("profiles.folder-access")}</legend>
          <label className="p2-checkbox-label"><input type="checkbox" aria-label={t("profiles.restrict-folders")} checked={draft.read_roots !== undefined || draft.write_roots !== undefined} onChange={(event) => onChange(setFolderAclEnabled(draft, event.target.checked))} />{t("profiles.restrict-folders")}</label>
          {(draft.read_roots !== undefined || draft.write_roots !== undefined) && <>
            <ListField label={t("profiles.read-folders")} lines values={draft.read_roots ?? []} onChange={(values) => onChange({ ...draft, read_roots: values })} />
            <ListField label={t("profiles.write-folders")} lines values={draft.write_roots ?? []} onChange={(values) => onChange({ ...draft, write_roots: values })} />
            <p className="p2-muted">{t("profiles.folder-hint")}</p>
          </>}
        </fieldset>
        <fieldset className="p2-workspaces"><legend>{t("profiles.workspaces")}</legend>
          {draft.external_workspace_refs.map((workspace, index) => <div className="p2-workspace" key={index}>
            <div className="p2-heading-row"><strong>{t("profiles.workspace", { index: index + 1 })}</strong><button className="v2-text-button" type="button" aria-label={t("profiles.remove-workspace", { index: index + 1 })} onClick={() => onChange({ ...draft, external_workspace_refs: draft.external_workspace_refs.filter((_, current) => current !== index) })}>{t("secrets.delete")}</button></div>
            <div className="p2-workspace-fields">
              <label>{t("callLog.machine")}<input aria-label={t("profiles.workspace-machine", { index: index + 1 })} required value={workspace.machine_id} onChange={(event) => updateWorkspace(index, "machine_id", event.target.value)} /></label>
              <label>{t("profiles.path")}<input aria-label={t("profiles.workspace-path", { index: index + 1 })} required value={workspace.workspace_path} onChange={(event) => updateWorkspace(index, "workspace_path", event.target.value)} /></label>
              <label>{t("profiles.startup-doc")}<input aria-label={t("profiles.workspace-document", { index: index + 1 })} value={workspace.startup_document} onChange={(event) => updateWorkspace(index, "startup_document", event.target.value)} /></label>
              <label>{t("profiles.shell-target")}<input aria-label={t("profiles.workspace-shell", { index: index + 1 })} required value={workspace.shell_target} onChange={(event) => updateWorkspace(index, "shell_target", event.target.value)} /></label>
            </div>
          </div>)}
          <button className="v2-button" type="button" onClick={() => onChange({ ...draft, external_workspace_refs: [...draft.external_workspace_refs, emptyWorkspace()] })}>{t("profiles.add-workspace")}</button>
        </fieldset>
      </fieldset>
    </details>
  </form>;
}

export default function ProfilesScreen() {
  const [profiles, setProfiles] = useState<AccessProfile[]>([]);
  const [listState, setListState] = useState<State>("loading");
  const [listError, setListError] = useState<string | null>(null);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [draft, setDraft] = useState<AccessProfile | null>(null);
  const [saved, setSaved] = useState<AccessProfile | null>(null);
  const [etag, setEtag] = useState<string | null>(null);
  const [profileState, setProfileState] = useState<State>("empty");
  const [message, setMessage] = useState<string | null>(null);
  const [saveConfirmed, setSaveConfirmed] = useState(false);
  const [creating, setCreating] = useState(false);
  const [saving, setSaving] = useState(false);
  const [editorVersion, setEditorVersion] = useState(0);
  const [catalog, setCatalog] = useState<ProfileToolCatalog | null>(null);
  const [catalogError, setCatalogError] = useState(false);
  const [machines, setMachines] = useState<ConnectionMachine[]>([]);
  const [clients, setClients] = useState<ClientInventoryItem[] | null>(null);
  const requestNumber = useRef(0);
  const listRequest = useRef(0);
  const catalogRequest = useRef(0);
  const mounted = useRef(true);
  const savingNow = useRef(false);

  async function loadProfile(id: string, keepStaleDraft = false): Promise<void> {
    const request = ++requestNumber.current;
    setSelectedId(id); setCreating(false); setMessage(null); setSaveConfirmed(false);
    if (keepStaleDraft) setProfileState("reloading");
    else { setProfileState("loading"); setDraft(null); setSaved(null); setEtag(null); }
    try {
      const result = await getAccessProfile(id);
      if (!mounted.current || request !== requestNumber.current) return;
      setDraft(result.value); setSaved(result.value); setEtag(result.etag); setProfileState("ready"); setEditorVersion((current) => current + 1);
    } catch (error) {
      if (!mounted.current || request !== requestNumber.current) return;
      setProfileState(keepStaleDraft ? "stale" : "error"); setMessage(errorMessage(error, t("profiles.load-profile-failed")));
    }
  }

  async function loadProfiles(selectFirst = false): Promise<void> {
    const selection = requestNumber.current;
    const request = ++listRequest.current;
    setListState("loading"); setListError(null);
    try {
      const result = await getAccessProfiles();
      if (!mounted.current || request !== listRequest.current) return;
      setProfiles(result); setListState(result.length ? "ready" : "empty");
      if (selectFirst && selection === requestNumber.current && result[0]) void loadProfile(result.find((profile) => !isReadyProfile(profile.id))?.id ?? result[0].id);
    } catch (error) {
      if (!mounted.current || request !== listRequest.current) return;
      setListState("error"); setListError(errorMessage(error, t("profiles.load-list-failed")));
    }
  }

  async function loadCatalog(): Promise<void> {
    const request = ++catalogRequest.current;
    setCatalogError(false);
    try { const result = await getProfileToolCatalog(); if (mounted.current && request === catalogRequest.current) setCatalog(result); }
    catch { if (mounted.current && request === catalogRequest.current) setCatalogError(true); }
  }

  useEffect(() => {
    mounted.current = true;
    let active = true;
    void loadProfiles(true);
    void loadCatalog();
    void getAccessInventory().then((inventory) => { if (active) setMachines(connectionInventory(inventory).machines); }).catch(() => { /* Canonical targets still group sources; no invented host names. */ });
    void getClients().then((result) => { if (active) setClients(result); }).catch(() => { /* Usage is optional and remains t("profiles.no-data"). */ });
    return () => { active = false; mounted.current = false; requestNumber.current += 1; listRequest.current += 1; catalogRequest.current += 1; };
  }, []);

  function startCreate(source?: AccessProfile): void {
    requestNumber.current += 1;
    setCreating(true); setSelectedId(null); setSaved(null); setEtag("*"); setProfileState("ready"); setMessage(null); setSaveConfirmed(false); setEditorVersion((current) => current + 1);
    setDraft(source ? copyProfile(source, profiles.map((profile) => profile.id), t("profiles.copy-name", { profile: source.name })) : newProfile(catalog?.root_tools_supported ?? (saved?.root_tools !== undefined || profiles.some((profile) => profile.root_tools !== undefined))));
  }

  async function saveProfile(): Promise<void> {
    if (!draft || !etag || savingNow.current || profileState !== "ready" || !draft.id.trim() || !draft.name.trim() || isReadyProfile(draft.id.trim())) return;
    const request = requestNumber.current;
    savingNow.current = true; setSaving(true); setMessage(null); setSaveConfirmed(false);
    try {
      const result = await putAccessProfile(draft, etag);
      if (!mounted.current) return;
      listRequest.current += 1;
      setProfiles((current) => current.some((profile) => profile.id === result.value.id) ? current.map((profile) => profile.id === result.value.id ? result.value : profile) : [...current, result.value]);
      setListState("ready");
      if (request !== requestNumber.current) return;
      setDraft(result.value); setSaved(result.value); setEtag(result.etag); setSelectedId(result.value.id); setCreating(false); setProfileState("ready"); setSaveConfirmed(true); setEditorVersion((current) => current + 1);
    } catch (error) {
      if (!mounted.current || request !== requestNumber.current) return;
      if (error instanceof ApiError && error.status === 412) {
        setProfileState(creating ? "ready" : "stale");
        setMessage(creating ? t("profiles.id-in-use") : null);
      } else {
        setProfileState("ready");
        setMessage(errorMessage(error, t("profiles.save-failed")));
      }
    } finally { savingNow.current = false; if (mounted.current) setSaving(false); }
  }

  const usage = clients === null ? null : logicalConnections(clients).filter((client) => client.registered && !client.revoked_at && !["expired", "revoked"].includes(client.status));

  function profileRow(profile: AccessProfile, label: string, color: string) {
    const count = usage?.filter((client) => client.profile_id === profile.id).length;
    return <button type="button" key={profile.id} className={`p2-profile-row ${selectedId === profile.id ? "is-selected" : ""}`} aria-current={selectedId === profile.id ? "true" : undefined} onClick={() => void loadProfile(profile.id)}>
      <span className="p2-profile-dot" style={{ backgroundColor: color }} aria-hidden="true" /><span className="p2-profile-label">{label}</span><span className="p2-profile-count" title={t("profiles.connections-count")}>{count === undefined ? "—" : number(count)}</span>
    </button>;
  }

  return <div className="v2-page p2-page">
    <header className="p2-page-heading"><h1>{t("nav.profiles")}</h1><button className="v2-button v2-primary" type="button" onClick={() => startCreate()} disabled={saving}>{t("profiles.add")}</button></header>
    <div className="p2-layout">
      <aside className="p2-sidebar" aria-label={t("profiles.list")}>
        <section className="p2-card p2-profile-list">
          <h2>{t("profiles.presets")}</h2>{readyProfiles.map((preset) => { const profile = profiles.find((item) => item.id === preset.id); return profile ? profileRow(profile, t(preset.labelKey), preset.color)
            : <div className="p2-profile-row is-unavailable" key={preset.id}><span className="p2-profile-dot" style={{ backgroundColor: preset.color }} aria-hidden="true" /><span className="p2-profile-label">{t(preset.labelKey)}</span><span className="p2-muted">{t("profiles.no-data")}</span></div>; })}
          <h2>{t("profiles.custom")}</h2>{profiles.filter((profile) => !isReadyProfile(profile.id)).map((profile) => profileRow(profile, profile.name || profile.id, "#FF9F0A"))}
          {listState === "loading" && <p className="p2-list-state" role="status">{t("profiles.loading-list")}</p>}
          {listState === "ready" && !profiles.some((profile) => !isReadyProfile(profile.id)) && <p className="p2-list-state">{t("profiles.no-custom")}</p>}
          {listState === "empty" && <div className="p2-list-state"><p>{t("profiles.empty")}</p>{!creating && <button className="v2-text-button" type="button" onClick={() => startCreate()}>{t("profiles.create")}</button>}</div>}
          {listState === "error" && <div className="p2-list-state" role="alert"><strong>{t("profiles.load-list-error")}</strong><p>{listError}</p><button className="v2-text-button" type="button" onClick={() => void loadProfiles(!draft)}>{t("profiles.retry-list")}</button></div>}
        </section>
        <section className="p2-card p2-cleanup" aria-label={t("profiles.old-test-profile-section")}><span className="p2-cleanup-icon" aria-hidden="true">▦</span><span>{t("profiles.old-test-profiles")}<br /><span className="p2-muted">{t("profiles.no-data")}</span></span></section>
      </aside>
      <section className="p2-detail" aria-label={t("profiles.selected-profile")}>
        {draft ? <ProfileEditor key={editorVersion} draft={draft} saved={saved} creating={creating} state={profileState} message={saveConfirmed ? t("profiles.saved-profile") : message} saveConfirmed={saveConfirmed} saving={saving} catalog={catalog} catalogError={catalogError} machines={machines} clients={clients}
          onChange={setDraft} onSave={() => void saveProfile()} onReload={() => { if (selectedId) void loadProfile(selectedId, true); }} onReloadCatalog={() => void loadCatalog()}
          onCopy={() => startCreate(draft)} onCancel={() => { if (profiles[0]) void loadProfile(profiles[0].id); else { requestNumber.current += 1; setDraft(null); setCreating(false); setProfileState("empty"); } }} />
          : profileState === "error" ? <div className="p2-card p2-callout" role="alert"><span>{message}</span><button className="v2-text-button" type="button" onClick={() => { if (selectedId) void loadProfile(selectedId); }}>{t("profiles.retry-profile")}</button></div>
            : <div className="p2-card p2-empty" role="status">{profileState === "loading" || listState === "loading" ? t("profiles.loading-profile") : t("profiles.select-profile")}</div>}
      </section>
    </div>
  </div>;
}
