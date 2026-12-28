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
  if (!credential) throw new Error("no credential");
  const response = credential.response as AuthenticatorAssertionResponse;
  return { assertion: { id: credential.id, rawId: encode(credential.rawId), type: credential.type, response: {
    clientDataJSON: encode(response.clientDataJSON), authenticatorData: encode(response.authenticatorData), signature: encode(response.signature),
    userHandle: response.userHandle ? encode(response.userHandle) : null } } } as unknown as VaultFields;
}

export default function SecretReveal({ reference, name, onClose }: { reference: string; name: string; onClose: () => void }) {
  const [proof, setProof] = useState<Proof | null>(null);
  const [value, setValue] = useState<string | null>(null);
  const [error, setError] = useState("");
  const [copied, setCopied] = useState("");
  const [busy, setBusy] = useState(false);
  const password = useRef<HTMLInputElement>(null);
  const code = useRef<HTMLInputElement>(null);

  const begin = useCallback(async () => {
    try { setProof(await vault<Proof>("reveal_begin", { ref: reference })); }
    catch { setProof(null); setError("Хаб не может сейчас проверить вход. Откройте панель по https и войдите в неё паролем."); }
  }, [reference]);
  useEffect(() => { void begin(); }, [begin]);
  useEffect(() => {
    if (value === null) return;
    const timer = window.setTimeout(onClose, shownFor * 1000);
    return () => window.clearTimeout(timer);
  }, [value, onClose]);

  async function show(fields: VaultFields | Promise<VaultFields>, refusal: string) {
    setBusy(true); setError("");
    try { setValue((await vault<{ value: string }>("reveal", { ref: reference, ...await fields })).value); }
    catch {
      // A refused proof is spent, the next try needs a new one.
      setError(refusal); await begin();
    } finally { setBusy(false); }
  }
  async function copy() {
    try { await navigator.clipboard.writeText(value ?? ""); setCopied("Скопировано"); }
    catch { setCopied("Не скопировалось, выделите значение вручную"); }
  }

  return <V2Dialog title={name} busy={busy} onClose={onClose}>
    {error && <p className="v2-error" role="alert">{error}</p>}
    {value !== null ? <div className="v2-form">
      <label>Значение<textarea aria-label="Значение секрета" readOnly rows={Math.min(8, value.split("\n").length)} value={value} spellCheck={false} /></label>
      <p className="v2-muted">Скроется само через минуту.</p>
      <div className="v2-dialog-actions"><span role="status" className="v2-muted">{copied}</span><button className="v2-button" type="button" onClick={onClose}>Скрыть</button><button className="v2-button v2-primary" type="button" onClick={() => void copy()}>Копировать</button></div>
    </div> : proof?.publicKey ? <div className="v2-form"><p>Подтвердите, что это вы.</p>
      <div className="v2-dialog-actions"><button className="v2-button v2-primary" type="button" disabled={busy} onClick={() => void show(passkey(proof.publicKey!), "Ключ входа не подтвердил просмотр. Попробуйте ещё раз.")}>Подтвердить ключом входа</button></div>
    </div> : proof?.code === "missing" ? <p>Хаб требует второй фактор, а он ещё не настроен. Настройте его в разделе <a href="#security">«Безопасность»</a>.</p>
      : proof?.password ? <form className="v2-form" autoComplete="off" onSubmit={(event) => {
        event.preventDefault();
        void show({ password: password.current!.value, ...(proof.code ? { code: code.current!.value } : {}) }, proof.code ? "Пароль или код не подошёл. Попробуйте ещё раз." : "Пароль не подошёл. Попробуйте ещё раз.");
        password.current!.value = ""; if (code.current) code.current.value = "";
      }}>
        <label>Пароль, с которым вы входите в эту панель<input ref={password} type="password" name="password" autoComplete="current-password" required autoFocus /></label>
        {proof.code && <label>Код из приложения<input ref={code} name="code" inputMode="numeric" autoComplete="one-time-code" required /></label>}
        <div className="v2-dialog-actions"><button className="v2-button" type="button" onClick={onClose}>Отмена</button><button className="v2-button v2-primary" disabled={busy}>Показать</button></div>
      </form> : !error && <p role="status" className="v2-muted">Готовлю проверку…</p>}
  </V2Dialog>;
}
