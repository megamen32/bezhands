import { type MessageKey, t } from "./i18n";
import { useCallback, useEffect, useRef, useState } from "react";
import V2Dialog from "./V2Dialog";
import { vault, type VaultFields } from "./vault";

type PublicKey = Omit<PublicKeyCredentialRequestOptions, "challenge" | "allowCredentials"> & { challenge: string; allowCredentials?: Array<Omit<PublicKeyCredentialDescriptor, "id"> & { id: string }> };
/** What the Hub asks for: a password, a code only when one is set up, or a passkey. */
type Proof = { password?: boolean; code?: "required" | "missing"; publicKey?: PublicKey };

const shownFor = 60;
const decode = (value: string) => Uint8Array.from(atob(value.replace(/-/g, "+").replace(/_/g, "/") + "=".repeat((4 - value.length % 4) % 4)), (char) => char.charCodeAt(0));
const encode = (value: ArrayBuffer) => btoa(Array.from(new Uint8Array(value), (byte) => String.fromCharCode(byte)).join("")).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");

async function passkey(request: PublicKey): Promise<VaultFields> {
  const credential = await navigator.credentials.get({ publicKey: { ...request, challenge: decode(request.challenge), allowCredentials: request.allowCredentials?.map((item) => ({ ...item, id: decode(item.id) })) } }) as PublicKeyCredential | null;
  if (!credential) throw new Error(t("secretReveal.no-credential"));
  const response = credential.response as AuthenticatorAssertionResponse;
  return { assertion: { id: credential.id, rawId: encode(credential.rawId), type: credential.type, response: {
    clientDataJSON: encode(response.clientDataJSON), authenticatorData: encode(response.authenticatorData), signature: encode(response.signature),
    userHandle: response.userHandle ? encode(response.userHandle) : null } } } as unknown as VaultFields;
}

export default function SecretReveal({ reference, name, onClose }: { reference: string; name: string; onClose: () => void }) {
  const [proof, setProof] = useState<Proof | null>(null);
  const [value, setValue] = useState<string | null>(null);
  const [error, setError] = useState<MessageKey | null>(null);
  const [copied, setCopied] = useState<MessageKey | null>(null);
  const [busy, setBusy] = useState(false);
  const password = useRef<HTMLInputElement>(null);
  const code = useRef<HTMLInputElement>(null);

  const begin = useCallback(async () => {
    try { setProof(await vault<Proof>("reveal_begin", { ref: reference })); }
    catch { setProof(null); setError("secretReveal.proof-unavailable"); }
  }, [reference]);
  useEffect(() => { void begin(); }, [begin]);
  useEffect(() => {
    if (value === null) return;
    const timer = window.setTimeout(onClose, shownFor * 1000);
    return () => window.clearTimeout(timer);
  }, [value, onClose]);

  async function show(fields: VaultFields | Promise<VaultFields>, refusal: MessageKey) {
    setBusy(true); setError(null);
    try { setValue((await vault<{ value: string }>("reveal", { ref: reference, ...await fields })).value); }
    catch {
      // A refused proof is spent, the next try needs a new one.
      setError(refusal); await begin();
    } finally { setBusy(false); }
  }
  async function copy() {
    try { await navigator.clipboard.writeText(value ?? ""); setCopied("secretReveal.copied"); }
    catch { setCopied("secretReveal.copy-failed"); }
  }

  return <V2Dialog title={name} busy={busy} onClose={onClose}>
    {error && <p className="v2-error" role="alert">{t(error)}</p>}
    {value !== null ? <div className="v2-form">
      <label>{t("secretForm.value")}<textarea aria-label={t("secretReveal.secret-value")} readOnly rows={Math.min(8, value.split("\n").length)} value={value} spellCheck={false} /></label>
      <p className="v2-muted">{t("secretReveal.auto-hide")}</p>
      <div className="v2-dialog-actions"><span role="status" className="v2-muted">{copied && t(copied)}</span><button className="v2-button" type="button" onClick={onClose}>{t("secretReveal.hide")}</button><button className="v2-button v2-primary" type="button" onClick={() => void copy()}>{t("secretReveal.copy")}</button></div>
    </div> : proof?.publicKey ? <div className="v2-form"><p>{t("secretReveal.verify")}</p>
      <div className="v2-dialog-actions"><button className="v2-button v2-primary" type="button" disabled={busy} onClick={() => void show(passkey(proof.publicKey!), "secretReveal.passkey-denied")}>{t("secretReveal.use-passkey")}</button></div>
    </div> : proof?.code === "missing" ? <p>{t("secretReveal.mfa-required")} <a href="#security">{t("secretReveal.set-up-mfa")}</a></p>
      : proof?.password ? <form className="v2-form" autoComplete="off" onSubmit={(event) => {
        event.preventDefault();
        void show({ password: password.current!.value, ...(proof.code ? { code: code.current!.value } : {}) }, proof.code ? "secretReveal.code-denied" : "secretReveal.password-denied");
        password.current!.value = ""; if (code.current) code.current.value = "";
      }}>
        <label>{t("secretReveal.password")}<input ref={password} type="password" name="password" autoComplete="current-password" required autoFocus /></label>
        {proof.code && <label>{t("secretReveal.code")}<input ref={code} name="code" inputMode="numeric" autoComplete="one-time-code" required /></label>}
        <div className="v2-dialog-actions"><button className="v2-button" type="button" onClick={onClose}>{t("secretForm.cancel")}</button><button className="v2-button v2-primary" disabled={busy}>{t("secretReveal.show")}</button></div>
      </form> : !error && <p role="status" className="v2-muted">{t("secretReveal.preparing")}</p>}
  </V2Dialog>;
}
