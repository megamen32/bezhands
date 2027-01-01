import { t } from "./i18n";
import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";
import {
  ApiError,
  createBootstrapLink,
  getAccessProfiles,
  getBootstrapLinks,
  revokeBootstrapLink,
  type AccessProfile,
  type BootstrapLink,
  type CreatedBootstrapLink,
} from "./api";
import { formatTimestamp } from "./ui/format";
import "./BootstrapLinks.css";

const statusLabels: Record<BootstrapLink["status"], string> = {
  get active() { return t("bootstrap.active"); },
  get expired() { return t("bootstrap.expired"); },
  get revoked() { return t("bootstrap.revoked"); },
};

function messageFor(error: unknown): string {
  if (error instanceof ApiError && error.status === 401) return t("bootstrap.your-session-has-ended-sign");
  if (error instanceof ApiError && error.status === 403) return t("bootstrap.administrator-access-is-required-to");
  if (error instanceof TypeError) return t("bootstrap.could-not-reach-bezhands");
  return error instanceof Error ? error.message : t("bootstrap.the-request-could-not-be");
}

function effectiveStatus(link: BootstrapLink): BootstrapLink["status"] {
  if (link.status === "revoked" || link.revoked_at > 0) return "revoked";
  return link.expires_at <= Date.now() / 1000 ? "expired" : link.status;
}

export default function BootstrapLinks() {
  const [items, setItems] = useState<BootstrapLink[]>([]);
  const [profiles, setProfiles] = useState<AccessProfile[]>([]);
  const [label, setLabel] = useState("");
  const [profileId, setProfileId] = useState("");
  const [ttlDays, setTtlDays] = useState("7");
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState<string | null>(null);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [creationUnknown, setCreationUnknown] = useState(false);
  const [created, setCreated] = useState<CreatedBootstrapLink | null>(null);
  const request = useRef(0);
  const promptRef = useRef<HTMLTextAreaElement>(null);
  const urlRef = useRef<HTMLInputElement>(null);

  const load = useCallback(async () => {
    const current = ++request.current;
    setLoading(true);
    setError("");
    try {
      const [links, availableProfiles] = await Promise.all([getBootstrapLinks(), getAccessProfiles()]);
      if (request.current !== current) return;
      setItems(links);
      setProfiles(availableProfiles);
      setProfileId((value) => availableProfiles.some((profile) => profile.id === value) ? value : "");
      setCreated((value) => value && links.some((link) => link.id === value.link.id && effectiveStatus(link) === "active") ? value : null);
      setCreationUnknown(false);
    } catch (reason) {
      if (request.current === current) setError(messageFor(reason));
    } finally {
      if (request.current === current) setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
    return () => { request.current += 1; };
  }, [load]);

  const days = Number(ttlDays);
  const selectedProfile = profiles.find((profile) => profile.id === profileId);
  const canCreate = label.trim().length > 0 && !!selectedProfile && Number.isInteger(days) && days >= 1 && days <= 3650;

  async function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!canCreate || busy || loading || creationUnknown) return;
    setBusy("create");
    setError("");
    setNotice("");
    try {
      const result = await createBootstrapLink({ label: label.trim(), profile_id: profileId, ttl_days: days });
      setCreated(result);
      setItems((current) => [result.link, ...current.filter((link) => link.id !== result.link.id)]);
      setNotice(t("bootstrap.link-created-copy-the-message"));
    } catch (reason) {
      const uncertain = reason instanceof TypeError || (reason instanceof ApiError && reason.status >= 500);
      setCreationUnknown(uncertain);
      setError(uncertain
        ? t("bootstrap.no-confirmation-was-received-refresh", { v0: messageFor(reason) })
        : messageFor(reason));
    } finally {
      setBusy(null);
    }
  }

  async function copy(kind: "prompt" | "url") {
    if (!created) return;
    setError("");
    setNotice("");
    const value = kind === "prompt" ? created.prompt : created.url;
    try {
      await navigator.clipboard.writeText(value);
      setNotice(kind === "prompt" ? t("bootstrap.message-copied-paste-it-into") : t("bootstrap.link-copied"));
    } catch {
      const element = kind === "prompt" ? promptRef.current : urlRef.current;
      element?.focus();
      element?.select();
      setError(t("bootstrap.the-browser-blocked-copying-the"));
    }
  }

  async function revoke(link: BootstrapLink) {
    if (busy || loading) return;
    setBusy(link.id);
    setError("");
    setNotice("");
    try {
      await revokeBootstrapLink(link.id);
      setItems((current) => current.map((item) => item.id === link.id ? { ...item, status: "revoked" } : item));
      setCreated((current) => current?.link.id === link.id ? null : current);
      setNotice(t("bootstrap.access-for-was-revoked-the", { v0: link.label }));
    } catch (reason) {
      setError(messageFor(reason));
    } finally {
      setBusy(null);
    }
  }

  return <>
    <header className="topbar">
      <div><h1>{t("bootstrap.external-agents")}</h1></div>
      <button className="button secondary topbar-action" type="button" disabled={loading || busy !== null} onClick={() => void load()}>
        {loading ? t("bootstrap.loading") : t("bootstrap.refresh")}
      </button>
    </header>
    <div className="content-wrap bootstrap-links">
      <p className="lede bootstrap-intro">{t("bootstrap.send-the-agent-a-single")}</p>

      {error && <div className="bootstrap-error" role="alert">{error}</div>}
      {notice && <div className="bootstrap-notice" role="status">{notice}</div>}

      <section className="card bootstrap-card" aria-labelledby="bootstrap-create-title">
        <div className="card-heading"><div><h2 id="bootstrap-create-title">{t("bootstrap.create-a-temporary-link")}</h2></div></div>
        <form onSubmit={(event) => void create(event)}>
          <fieldset className="bootstrap-fields" disabled={loading || busy !== null}>
            <label className="bootstrap-field" htmlFor="bootstrap-label">
              <span>{t("bootstrap.connection-name")}</span>
              <input id="bootstrap-label" value={label} onChange={(event) => setLabel(event.target.value)} placeholder={t("bootstrap.for-example-z-ai-for")} maxLength={120} required autoComplete="off" />
            </label>
            <label className="bootstrap-field" htmlFor="bootstrap-profile">
              <span>{t("bootstrap.access-profile")}</span>
              <select id="bootstrap-profile" value={profileId} onChange={(event) => setProfileId(event.target.value)} required>
                <option value="">{loading ? t("bootstrap.loading-profiles") : t("bootstrap.select-a-profile")}</option>
                {profiles.map((profile) => <option key={profile.id} value={profile.id}>{profile.name} · {profile.access_mode === "readonly" ? t("bootstrap.read-only") : t("bootstrap.read-and-write")}</option>)}
              </select>
            </label>
            <label className="bootstrap-field bootstrap-ttl" htmlFor="bootstrap-ttl">
              <span>{t("bootstrap.expires-after-days")}</span>
              <input id="bootstrap-ttl" type="number" min="1" max="3650" step="1" value={ttlDays} onChange={(event) => setTtlDays(event.target.value)} required />
            </label>
          </fieldset>
          {selectedProfile && <p className="bootstrap-hint">{t("bootstrap.profile")}{selectedProfile.name}{t("bootstrap.determines-which-servers-tools-and")}</p>}
          {!loading && profiles.length === 0 && !error && <p className="bootstrap-hint">{t("bootstrap.first") + " "}<a href="#profiles">{t("bootstrap.create-an-access-profile")}</a>{t("bootstrap.to-choose-what-the-external")}</p>}
          <div className="bootstrap-form-footer">
            <p className="bootstrap-hint">{t("bootstrap.links-expire-after-7-days")}</p>
            <button className="button primary" type="submit" disabled={!canCreate || loading || busy !== null || creationUnknown}>{busy === "create" ? t("bootstrap.creating") : t("bootstrap.create-link")}</button>
          </div>
        </form>
      </section>

      {created && effectiveStatus(created.link) === "active" && <section className="card bootstrap-card bootstrap-issued" aria-labelledby="bootstrap-issued-title">
        <div className="card-heading">
          <div><h2 id="bootstrap-issued-title">{t("bootstrap.message-for-the-agent")}</h2></div>
          <span className="bootstrap-expiry">{t("bootstrap.expires") + " "}{formatTimestamp(created.link.expires_at)}</span>
        </div>
        <label className="bootstrap-field" htmlFor="bootstrap-prompt">
          <span>{t("bootstrap.copy-the-message-and-add")}</span>
          <textarea id="bootstrap-prompt" ref={promptRef} value={created.prompt} readOnly rows={6} spellCheck={false} />
        </label>
        <div className="bootstrap-copy-row">
          <button className="button primary" type="button" onClick={() => void copy("prompt")}>{t("bootstrap.copy-message")}</button>
          <button className="button secondary" type="button" onClick={() => void copy("url")}>{t("bootstrap.copy-link")}</button>
        </div>
        <label className="bootstrap-field bootstrap-url" htmlFor="bootstrap-url">
          <span>{t("bootstrap.link-to-instructions-and-client")}</span>
          <input id="bootstrap-url" ref={urlRef} value={created.url} readOnly spellCheck={false} />
        </label>
        <p className="bootstrap-hint">{t("bootstrap.save-the-link-now-it")}</p>
      </section>}

      <section className="card bootstrap-card" aria-labelledby="bootstrap-list-title">
        <div className="card-heading">
          <div><h2 id="bootstrap-list-title">{t("bootstrap.temporary-links")}</h2></div>
          <span className="bootstrap-count">{items.length}</span>
        </div>
        {loading && <p className="bootstrap-hint" role="status">{t("bootstrap.loading-connections")}</p>}
        {!loading && items.length === 0 && !error && <p className="bootstrap-empty">{t("bootstrap.no-links-yet-use-the")}</p>}
        {items.length > 0 && <div className="bootstrap-table-wrap"><table className="bootstrap-table">
          <thead><tr><th scope="col">{t("bootstrap.connection")}</th><th scope="col">{t("bootstrap.profile-2")}</th><th scope="col">{t("bootstrap.expires-2")}</th><th scope="col">{t("bootstrap.status")}</th><th scope="col"><span className="bootstrap-visually-hidden">{t("bootstrap.actions")}</span></th></tr></thead>
          <tbody>{items.map((link) => {
            const status = effectiveStatus(link);
            const profile = profiles.find((value) => value.id === link.profile_id);
            return <tr key={link.id}>
              <td><strong>{link.label}</strong><span className="bootstrap-created-at">{t("bootstrap.created") + " "}{formatTimestamp(link.created_at)}</span></td>
              <td>{profile?.name || link.profile_id}</td>
              <td>{formatTimestamp(link.expires_at)}</td>
              <td><span className={`bootstrap-status bootstrap-status-${status}`}>{statusLabels[status]}</span></td>
              <td>{status === "active" && <button className="button danger" type="button" disabled={busy !== null || loading} onClick={() => void revoke(link)} aria-label={t("bootstrap.revoke-access-for", { v0: link.label })}>{busy === link.id ? t("bootstrap.revoking") : t("bootstrap.revoke")}</button>}</td>
            </tr>;
          })}</tbody>
        </table></div>}
      </section>
    </div>
  </>;
}
