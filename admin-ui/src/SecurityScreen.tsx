import { number, t } from "./i18n";
import { useCallback, useEffect, useState } from "react";
import { ErrorNotice, PageHeader } from "./ui/Primitives";

type Approval = { approval_id?: string; status?: string; tool?: string; target?: string; actor?: string };
type PresetResponse = { preset?: string; mfa_enrolled?: boolean; updated_at?: string };
type TelemetryResponse = { enabled?: boolean; local_only?: boolean; counters?: Record<string, unknown> };

type SecurityState = { preset: string; mfaEnrolled: boolean; heartbeat: boolean; telemetry: boolean; unread: { preset: boolean; heartbeat: boolean; telemetry: boolean } };
const initialState: SecurityState = { preset: "working_default", mfaEnrolled: false, heartbeat: false, telemetry: false, unread: { preset: false, heartbeat: false, telemetry: false } };

class RequestRefused extends Error {
  constructor(message: string, readonly code: string) { super(message); }
}

async function requestJson(path: string, init?: RequestInit): Promise<unknown> {
  const response = await fetch(path, { credentials: "same-origin", ...init, headers: { Accept: "application/json", "Content-Type": "application/json", ...(init?.headers ?? {}) } });
  const text = await response.text();
  let data: unknown = text;
  try { data = text ? JSON.parse(text) : {}; } catch { /* keep text */ }
  if (!response.ok) {
    const refusal = (typeof data === "object" && data ? data : {}) as { detail?: unknown; code?: unknown };
    throw new RequestRefused("detail" in refusal ? String(refusal.detail) : text || t("api.http-status", { status: response.status }), String(refusal.code ?? ""));
  }
  return data;
}

function decodeBase64Url(value: string): Uint8Array {
  const normalized = value.replace(/-/g, "+").replace(/_/g, "/") + "=".repeat((4 - value.length % 4) % 4);
  const raw = atob(normalized);
  return Uint8Array.from(raw, (char) => char.charCodeAt(0));
}
function encodeBase64Url(value: ArrayBuffer): string {
  let raw = "";
  for (const byte of new Uint8Array(value)) raw += String.fromCharCode(byte);
  return btoa(raw).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

type PasskeyRequest = Omit<PublicKeyCredentialRequestOptions, "challenge" | "allowCredentials"> & { challenge: string; allowCredentials?: Array<Omit<PublicKeyCredentialDescriptor, "id"> & { id: string }> };

async function confirmWithPasskey(): Promise<void> {
  const base = "/admin/api/security/mfa/webauthn/login/";
  const { publicKey } = await requestJson(`${base}begin`, { method: "POST", body: "{}" }) as { publicKey: PasskeyRequest };
  const credential = await navigator.credentials.get({ publicKey: { ...publicKey, challenge: decodeBase64Url(publicKey.challenge) as BufferSource, allowCredentials: publicKey.allowCredentials?.map((item) => ({ ...item, id: decodeBase64Url(item.id) as BufferSource })) } }) as PublicKeyCredential | null;
  if (!credential) throw new Error(t("security.no-passkey"));
  const response = credential.response as AuthenticatorAssertionResponse;
  await requestJson(`${base}finish`, { method: "POST", body: JSON.stringify({ id: credential.id, rawId: encodeBase64Url(credential.rawId), type: credential.type, response: { clientDataJSON: encodeBase64Url(response.clientDataJSON), authenticatorData: encodeBase64Url(response.authenticatorData), signature: encodeBase64Url(response.signature), userHandle: response.userHandle ? encodeBase64Url(response.userHandle) : null } }) });
}

/** A further passkey needs an answer of one that is already added. */
async function beginEnrollment(): Promise<unknown> {
  const begin = () => requestJson("/admin/api/security/mfa/webauthn/register/begin", { method: "POST", body: "{}" });
  try { return await begin(); } catch (caught) {
    if (!(caught instanceof RequestRefused) || caught.code !== "passkey_required") throw caught;
    await confirmWithPasskey();
    return begin();
  }
}

function approvalStatus(status?: string): string {
  if (status === "pending") return t("security.pending");
  if (status === "approved") return t("security.approved");
  if (status === "rejected") return t("security.rejected");
  return status || t("format.unknown");
}

export default function SecurityScreen() {
  const [state, setState] = useState<SecurityState>(initialState);
  const [approvals, setApprovals] = useState<Approval[]>([]);
  const [mfaCode, setMfaCode] = useState("");
  const [mfaResult, setMfaResult] = useState<unknown>(null);
  const [passkeyResult, setPasskeyResult] = useState<unknown>(null);
  const [telemetryInfo, setTelemetryInfo] = useState<TelemetryResponse | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const load = useCallback(async (signal?: AbortSignal) => {
    setBusy(true); setError(null);
    const read = <T,>(path: string) => requestJson(path, { signal }) as Promise<T>;
    const [preset, env, telemetry, waiting] = await Promise.allSettled([
      read<PresetResponse>("/admin/api/security/preset"), read<{ shellmcp_heartbeat?: boolean }>("/admin/api/security/env"),
      read<TelemetryResponse>("/admin/api/telemetry"), read<{ approvals?: Approval[] }>("/admin/api/approvals"),
    ]);
    if (signal?.aborted) return;
    const unread = { preset: preset.status === "rejected", heartbeat: env.status === "rejected", telemetry: telemetry.status === "rejected" };
    setState({
      preset: preset.status === "fulfilled" ? preset.value.preset || "working_default" : initialState.preset,
      mfaEnrolled: preset.status === "fulfilled" && Boolean(preset.value.mfa_enrolled),
      heartbeat: env.status === "fulfilled" && Boolean(env.value.shellmcp_heartbeat),
      telemetry: telemetry.status === "fulfilled" && Boolean(telemetry.value.enabled), unread,
    });
    setTelemetryInfo(telemetry.status === "fulfilled" ? telemetry.value : null);
    setApprovals(waiting.status === "fulfilled" && Array.isArray(waiting.value.approvals) ? waiting.value.approvals : []);
    const missing = [unread.preset && t("security.missing-preset"), unread.heartbeat && t("security.missing-heartbeat"), unread.telemetry && t("security.missing-telemetry"), waiting.status === "rejected" && t("security.missing-approvals")].filter(Boolean);
    if (missing.length) setError(t("security.read-incomplete", { sections: missing.join(", ") }));
    setBusy(false);
  }, []);

  useEffect(() => { const controller = new AbortController(); void load(controller.signal); return () => controller.abort(); }, [load]);

  const reauth = async (): Promise<boolean> => {
    const password = window.prompt(t("security.password-prompt"));
    if (password === null) return false;
    try {
      await requestJson("/admin/api/security/reauth", { method: "POST", body: JSON.stringify({ password, code: mfaCode.trim() }) });
      return true;
    } catch (caught) { setError(caught instanceof Error ? caught.message : t("security.reauth-failed")); return false; }
  };

  const savePreset = async () => {
    if (!await reauth()) return;
    setBusy(true); setError(null);
    try { await requestJson("/admin/api/security/preset", { method: "PUT", body: JSON.stringify({ preset: state.preset }) }); await load(); }
    catch (caught) { setError(caught instanceof Error ? caught.message : t("security.preset-save-failed")); }
    finally { setBusy(false); }
  };

  const enrollTotp = async () => {
    setBusy(true); setError(null);
    try { setMfaResult(await requestJson("/admin/api/security/mfa/totp/enroll", { method: "POST", body: "{}" })); }
    catch (caught) { setError(caught instanceof Error ? caught.message : t("security.totp-setup-failed")); }
    finally { setBusy(false); }
  };
  const verifyTotp = async () => {
    if (!mfaCode.trim()) { setError(t("security.enter-totp")); return; }
    setBusy(true); setError(null);
    try { setMfaResult(await requestJson("/admin/api/security/mfa/totp/verify", { method: "POST", body: JSON.stringify({ code: mfaCode.trim() }) })); await load(); }
    catch (caught) { setError(caught instanceof Error ? caught.message : t("security.bad-code")); }
    finally { setBusy(false); }
  };

  const enrollPasskey = async () => {
    setError(null);
    if (!window.PublicKeyCredential || !navigator.credentials?.create) { setError(t("security.no-webauthn")); return; }
    setBusy(true);
    try {
      const begin = await beginEnrollment() as { publicKey?: PublicKeyCredentialCreationOptions & { challenge: string; user?: { id: string }; excludeCredentials?: Array<PublicKeyCredentialDescriptor & { id: string }> } };
      if (!begin.publicKey) throw new Error(t("security.missing-webauthn-parameters"));
      const publicKey = { ...begin.publicKey, challenge: decodeBase64Url(begin.publicKey.challenge), user: begin.publicKey.user ? { ...begin.publicKey.user, id: decodeBase64Url(begin.publicKey.user.id) } : begin.publicKey.user, excludeCredentials: begin.publicKey.excludeCredentials?.map((item) => ({ ...item, id: decodeBase64Url(String(item.id)) })) } as PublicKeyCredentialCreationOptions;
      const credential = await navigator.credentials.create({ publicKey }) as PublicKeyCredential | null;
      if (!credential) throw new Error(t("security.passkey-cancelled"));
      const response = credential.response as AuthenticatorAttestationResponse;
      const result = await requestJson("/admin/api/security/mfa/webauthn/register/finish", { method: "POST", body: JSON.stringify({ id: credential.id, rawId: encodeBase64Url(credential.rawId), response: { clientDataJSON: encodeBase64Url(response.clientDataJSON), attestationObject: encodeBase64Url(response.attestationObject) }, type: credential.type }) });
      setPasskeyResult(result);
      await load();
    } catch (caught) { setError(caught instanceof Error ? caught.message : t("security.passkey-failed")); }
    finally { setBusy(false); }
  };

  const toggleHeartbeat = async (enabled: boolean) => {
    if (!await reauth()) return;
    setBusy(true); setError(null);
    try { await requestJson("/admin/api/security/heartbeat", { method: "POST", body: JSON.stringify({ enabled }) }); setState((current) => ({ ...current, heartbeat: enabled })); }
    catch (caught) { setError(caught instanceof Error ? caught.message : t("security.heartbeat-failed")); }
    finally { setBusy(false); }
  };
  const toggleTelemetry = async (enabled: boolean) => {
    setBusy(true); setError(null);
    try { const result = await requestJson("/admin/api/telemetry", { method: "PUT", body: JSON.stringify({ enabled }) }) as TelemetryResponse; setTelemetryInfo(result); setState((current) => ({ ...current, telemetry: enabled })); }
    catch (caught) { setError(caught instanceof Error ? caught.message : t("security.telemetry-failed")); }
    finally { setBusy(false); }
  };
  const decide = async (id: string, action: "approve" | "reject") => {
    setBusy(true); setError(null);
    try { await requestJson(`/admin/api/approvals/${encodeURIComponent(id)}`, { method: "POST", body: JSON.stringify({ action }) }); await load(); }
    catch (caught) { setError(caught instanceof Error ? caught.message : t("security.decide-failed")); }
    finally { setBusy(false); }
  };
  const rotateOAuth = async () => {
    if (!window.confirm(t("security.confirm-rotate"))) return;
    if (!await reauth()) return;
    setBusy(true); setError(null);
    try { await requestJson("/admin/api/auth/rotate-oauth", { method: "POST" }); await load(); }
    catch (caught) { setError(caught instanceof Error ? caught.message : t("security.rotate-failed")); }
    finally { setBusy(false); }
  };

  return <div className="page-shell">
    <PageHeader title={t("nav.security")} description={t("security.description")} actions={<button className="button secondary" type="button" disabled={busy} onClick={() => void load()}>{t("operations.refresh")}</button>} />
    <ErrorNotice message={error} />
    <section className="security-native-grid">
      <article className="card security-section"><div className="card-heading"><div><h2>{t("security.preset")}</h2></div><span className={`small-pill ${state.mfaEnrolled ? "" : "is-disabled"}`}>{state.mfaEnrolled ? t("security.mfa-on") : t("security.mfa-off")}</span></div><div className="security-body"><select aria-label={t("security.preset")} value={state.preset} disabled={state.unread.preset} onChange={(event) => setState({ ...state, preset: event.target.value })}><option value="working_default">{t("security.standard")}</option><option value="private_access">{t("security.trusted-only")}</option><option value="locked_down">{t("security.restricted")}</option></select><button className="button primary" type="button" disabled={busy || state.unread.preset} onClick={() => void savePreset()}>{t("security.save-preset")}</button><p className="muted-help">{t("security.restricted-requirement")}</p></div></article>
      <article className="card security-section"><div className="card-heading"><div><h2>{t("security.admin")}</h2></div></div><div className="security-body"><div className="security-inline"><button className="button secondary" type="button" disabled={busy} onClick={() => void enrollTotp()}>{t("security.setup-totp")}</button><input inputMode="numeric" value={mfaCode} onChange={(event) => setMfaCode(event.target.value)} placeholder={t("security.totp-example")} /><button className="button primary" type="button" disabled={busy} onClick={() => void verifyTotp()}>{t("security.verify")}</button></div><button className="button secondary" type="button" disabled={busy} onClick={() => void enrollPasskey()}>{t("security.add-passkey")}</button><a className="button secondary" href="/admin/root/">{t("nav.root-permissions")}</a>{mfaResult !== null && <pre className="raw-native-box compact-result">{JSON.stringify(mfaResult, null, 2)}</pre>}{passkeyResult !== null && <pre className="raw-native-box compact-result">{JSON.stringify(passkeyResult, null, 2)}</pre>}</div></article>
      <article className="card security-section"><div className="card-heading"><div><h2>{t("security.diagnostics")}</h2></div></div><div className="security-body"><label className="switch-line"><input type="checkbox" checked={state.heartbeat} disabled={state.unread.heartbeat} onChange={(event) => void toggleHeartbeat(event.target.checked)} /><span><strong>{t("security.heartbeat")}</strong><small>{t("security.heartbeat-purpose")}</small></span></label><label className="switch-line"><input type="checkbox" checked={state.telemetry} disabled={state.unread.telemetry} onChange={(event) => void toggleTelemetry(event.target.checked)} /><span><strong>{t("security.telemetry")}</strong><small>{t("security.local-only")}</small></span></label>{telemetryInfo && <pre className="raw-native-box compact-result">{JSON.stringify({ local_only: telemetryInfo.local_only, counters: telemetryInfo.counters ?? {} }, null, 2)}</pre>}</div></article>
      <article className="card security-section"><details className="danger-zone-details"><summary>{t("security.dangerous")}</summary><div className="security-body"><p className="muted-help">{t("security.rotate-warning")}</p><button className="button danger" type="button" disabled={busy} onClick={() => void rotateOAuth()}>{t("security.rotate")}</button></div></details></article>
      <article className="card security-section approvals-section"><div className="card-heading"><div><h2>{t("security.approvals")}</h2></div><span className="count-pill">{number(approvals.filter((item) => item.status === "pending").length)}</span></div><div className="approval-list">{approvals.length === 0 ? <div className="compact-empty"><strong>{t("security.approvals-empty")}</strong><span>{t("security.nothing-pending")}</span></div> : approvals.map((approval) => <article className="approval-row" key={approval.approval_id}><div><strong>{approval.tool || t("security.operation")}</strong><small>{approval.target || "—"} · {approval.actor || "—"} · {approvalStatus(approval.status)}</small></div>{approval.status === "pending" && <div className="row-actions"><button className="text-button" type="button" disabled={busy} onClick={() => void decide(approval.approval_id || "", "approve")}>{t("security.approve")}</button><button className="text-button danger-text" type="button" disabled={busy} onClick={() => void decide(approval.approval_id || "", "reject")}>{t("security.reject")}</button></div>}</article>)}</div></article>
    </section>
  </div>;
}
