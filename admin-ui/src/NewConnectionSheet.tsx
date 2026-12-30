import { displayError, locale, t } from "./i18n";
import { useRef, useState, type FormEvent } from "react";
import { issueMcpToken, type AccessProfile, type TokenResponse } from "./api";
import { accessLevelLabel, isBuiltinProfile, type AccessLevel } from "./accessLevels";
import { ensureAccessLevelProfile } from "./accessMutations";
import AccessLevelPicker from "./AccessLevelPicker";
import V2Dialog from "./V2Dialog";
import { connectionSetup, setupPrograms, type SetupProgram } from "./connectionSetup";
import "./NewConnectionSheet.css";

export type NewConnectionSheetProps = {
  profiles: AccessProfile[];
  knownTargets?: readonly string[];
  onClose: () => void;
  onIssued: (token: TokenResponse, profile: AccessProfile) => void;
  onUnknown?: () => void;
};

const minimumTTLDays = 1;
const maximumTTLDays = 3650;
const lastDay = (at: number) => new Intl.DateTimeFormat(locale(), { day: "numeric", month: "long", year: "numeric" }).format(at);

export default function NewConnectionSheet({ profiles, knownTargets, onClose, onIssued, onUnknown }: NewConnectionSheetProps) {
  const [clientId, setClientId] = useState("");
  const [ttlDays, setTtlDays] = useState("30");
  const [level, setLevel] = useState<AccessLevel>("readonly");
  const [customProfileId, setCustomProfileId] = useState("");
  const [issuing, setIssuing] = useState(false);
  const [outcomeUnknown, setOutcomeUnknown] = useState(false);
  const [error, setError] = useState("");
  const [program, setProgram] = useState<SetupProgram>("claude-code");
  const [copyMessage, setCopyMessage] = useState("");
  const [issued, setIssued] = useState<{ token: TokenResponse; profile: AccessProfile; level: AccessLevel; until: number } | null>(null);
  const inFlight = useRef(false);
  const completed = useRef(false);
  const unknownSubmission = useRef(false);
  const customProfiles = profiles.filter((profile) => !isBuiltinProfile(profile));
  const requestedDays = Number(ttlDays);
  const validTTL = ttlDays.trim() !== "" && Number.isInteger(requestedDays) && requestedDays >= minimumTTLDays && requestedDays <= maximumTTLDays;
  const validProfile = level !== "custom" || customProfiles.some((profile) => profile.id === customProfileId);
  const canIssue = Boolean(clientId.trim()) && validTTL && validProfile && !issuing && !issued && !outcomeUnknown;
  const mcpUrl = issued?.token.mcp_url?.trim() || `${window.location.origin}/mcp`;
  const mcpConfig = issued ? connectionSetup(program, mcpUrl, issued.token.access_token) : "";

  async function issue(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!canIssue || inFlight.current || completed.current || unknownSubmission.current) return;
    inFlight.current = true;
    setIssuing(true);
    setError("");
    let tokenAttempted = false;
    try {
      const { profile, role } = await ensureAccessLevelProfile({ level, profiles, customProfileId, knownTargets });
      tokenAttempted = true;
      const token = await issueMcpToken({
        client_id: clientId.trim(),
        ttl_days: requestedDays,
        access_mode: profile.access_mode,
        profile_id: profile.id,
        role,
      });
      completed.current = true;
      setIssued({ token, profile, level, until: Date.now() + requestedDays * 86400000 });
      // The token already exists. A list-refresh failure must not invite a
      // second issuance or erase the only copy currently shown to the user.
      try { onIssued(token, profile); }
      catch { setError(t("newConnection.token-issued-but-the-connections")); }
    } catch (failure) {
      const status = failure instanceof Error && "status" in failure ? failure.status : undefined;
      const definiteRejection = typeof status === "number" && status >= 400 && status < 500 && status !== 408;
      if (tokenAttempted && !definiteRejection) {
        // A transport failure can arrive after issuance committed. Keep this
        // sheet from issuing again until the user reconciles the inventory.
        unknownSubmission.current = true;
        setOutcomeUnknown(true);
        setError(t("newConnection.it-is-not-clear-whether"));
        try { onUnknown?.(); } catch { /* The unknown state remains visible. */ }
      } else {
        setError(displayError(failure, t("newConnection.could-not-issue-a-connection")));
      }
    } finally {
      inFlight.current = false;
      setIssuing(false);
    }
  }

  async function copy(value: string, label: string) {
    setCopyMessage("");
    setError("");
    if (!navigator.clipboard?.writeText) {
      setError(t("newConnection.clipboard-unavailable-select-and-copy"));
      return;
    }
    try {
      await navigator.clipboard.writeText(value);
      setCopyMessage(t("newConnection.copied", { v0: label }));
    } catch {
      setError(t("newConnection.could-not-copy-select-and"));
    }
  }

  return (
    <V2Dialog title={issued ? t("newConnection.connection-created") : t("newConnection.new-connection")} onClose={onClose} busy={issuing}>
      <div className="new-connection-sheet">
        {error && <p className="new-connection-error" role="alert">{error}</p>}
        {issued ? (
          <section className="new-connection-result" aria-label={t("newConnection.granted-access")}>
            <div className="new-connection-summary"><strong>{issued.token.client_id || clientId.trim()}</strong><span>{accessLevelLabel(issued.level)}{" " + t("newConnection.expires") + " "}{lastDay(issued.until)}</span></div>
            <p className="v2-success">{t("newConnection.paste-the-text-below-into")}</p>
            <label>{t("newConnection.which-application-are-you-connecting")}<select value={program} onChange={(event) => setProgram(event.target.value as SetupProgram)}>{setupPrograms.map((item) => <option key={item.id} value={item.id}>{item.label}</option>)}</select></label>
            <p className="new-connection-hint">{setupPrograms.find((item) => item.id === program)!.hint}</p>
            <label htmlFor="new-connection-config">{program === "claude-code" ? t("newConnection.command") : t("newConnection.application-configuration")}</label>
            <textarea id="new-connection-config" className="new-connection-config" value={mcpConfig} readOnly spellCheck={false} rows={program === "other" ? 10 : 5} />
            <button type="button" className="new-connection-primary" onClick={() => void copy(mcpConfig, t("newConnection.text"))}>{t("newConnection.copy")}</button>
            <details className="new-connection-parts"><summary>{t("newConnection.the-application-asks-for-the")}</summary>
            <label htmlFor="new-connection-token">{t("newConnection.connection-token")}</label>
            <textarea id="new-connection-token" className="new-connection-token" value={issued.token.access_token} readOnly spellCheck={false} rows={3} />
            <button type="button" className="new-connection-secondary" onClick={() => void copy(issued.token.access_token, t("newConnection.token"))}>{t("newConnection.copy-token")}</button>
            <label htmlFor="new-connection-url">{t("newConnection.mcp-url")}</label>
            <input id="new-connection-url" value={mcpUrl} readOnly />
            </details>
            <p className="new-connection-copy-status" role="status">{copyMessage}</p>
            <button type="button" className="new-connection-secondary" onClick={onClose}>{t("newConnection.done")}</button>
          </section>
        ) : (
          <form onSubmit={(event) => void issue(event)} aria-label={t("newConnection.new-token-based-connection")}>
            <p className="new-connection-hint">{t("newConnection.for-desktop-tools-such-as") + " "}<code>{mcpUrl}</code>.</p>
            <div className="new-connection-fields">
              <label>{t("newConnection.connection-name")}<input name="client-id" value={clientId} onChange={(event) => setClientId(event.target.value)} placeholder={t("newConnection.for-example-claude-code-laptop")} autoComplete="off" required disabled={issuing || outcomeUnknown} /></label>
              <div className="new-connection-field"><label>{t("newConnection.expires-after-days")}<input name="ttl-days" type="number" min={minimumTTLDays} max={maximumTTLDays} step="1" value={ttlDays} onChange={(event) => setTtlDays(event.target.value)} aria-invalid={!validTTL} aria-describedby="new-connection-ttl-hint" required disabled={issuing || outcomeUnknown} /></label><small id="new-connection-ttl-hint">{validTTL ? t("newConnection.valid-until", { v0: lastDay(Date.now() + requestedDays * 86400000) }) : t("newConnection.ttl-range", { min: minimumTTLDays, max: maximumTTLDays })}</small></div>
            </div>
            <div className="new-connection-levels"><h3>{t("newConnection.access-level")}</h3><AccessLevelPicker value={level} onChange={setLevel} disabled={issuing || outcomeUnknown} idPrefix="new-connection-level" /></div>
            {level === "custom" && <label>{t("newConnection.custom-profile")}<select value={customProfileId} onChange={(event) => setCustomProfileId(event.target.value)} disabled={issuing || outcomeUnknown} required><option value="">{t("newConnection.select-a-profile")}</option>{customProfiles.map((profile) => <option value={profile.id} key={profile.id}>{profile.name || profile.id}</option>)}</select>{customProfiles.length === 0 && <small>{t("newConnection.no-custom-profiles-yet")}</small>}</label>}
            <div className="new-connection-actions"><button type="button" className="new-connection-secondary" onClick={onClose} disabled={issuing}>{t("newConnection.cancel")}</button><button type="submit" className="new-connection-primary" disabled={!canIssue}>{issuing ? t("newConnection.issuing") : t("newConnection.issue-token")}</button></div>
          </form>
        )}
      </div>
    </V2Dialog>
  );
}
