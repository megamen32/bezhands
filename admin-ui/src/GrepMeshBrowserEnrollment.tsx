import { t } from "./i18n";
import { useState } from "react";
import { enableGrepMeshBrowser, getGrepMeshBrowserEnrollment, revokeMcpToken } from "./api";

export default function GrepMeshBrowserEnrollment({ onEnabled }: { onEnabled: () => void }) {
  const [state, setState] = useState<Awaited<ReturnType<typeof getGrepMeshBrowserEnrollment>>>();
  const [profileID, setProfileID] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const profile = state?.profiles.find((item) => item.id === profileID);

  async function review() {
    setBusy(true);
    setState(undefined);
    setProfileID("");
    setError("");
    try { setState(await getGrepMeshBrowserEnrollment()); }
    catch (failure) { setError(String(failure)); }
    finally { setBusy(false); }
  }

  async function enable() {
    if (!state || !profile) return;
    setBusy(true);
    setError("");
    try {
      await enableGrepMeshBrowser(state.subject, profile);
      setState(await getGrepMeshBrowserEnrollment());
      onEnabled();
    } catch (failure) {
      setError(String(failure));
    } finally { setBusy(false); }
  }

  async function revoke() {
    if (!state?.connection_id) return;
    setBusy(true);
    setError("");
    try {
      await revokeMcpToken(state.connection_id);
      setState(await getGrepMeshBrowserEnrollment());
      setProfileID("");
      onEnabled();
    } catch (failure) {
      setError(String(failure));
    } finally { setBusy(false); }
  }

  return <section className="card client-controls" aria-labelledby="grepmesh-browser-title">
    <h2 id="grepmesh-browser-title">{t("grepmeshBrowser.heading")}</h2>
    <p>{t("grepmeshBrowser.description")}</p>
    <button className="button" type="button" onClick={review} disabled={busy}>{t("grepmeshBrowser.verify")}</button>
    {error && <p role="alert">{error}</p>}
    {state && <>
      <p>{t("grepmeshBrowser.verified-account", { account: state.subject })}</p>
      {state.connection_id ? <>
        <p>{t("grepmeshBrowser.profile-connected", { id: state.profile_id ?? "—" })}</p>
        <button className="button" type="button" disabled={busy} onClick={revoke}>{t("grepmeshBrowser.revoke")}</button>
      </> : <>
        {state.profiles.length === 0 ? <p>{t("grepmeshBrowser.no-profile")}</p> : <>
          <label>{t("grepmeshBrowser.search-profile")} <select value={profileID} onChange={(event) => setProfileID(event.target.value)} disabled={busy}>
            <option value="">{t("grepmeshBrowser.choose-profile")}</option>
            {state.profiles.map((item) => <option key={item.id} value={item.id}>{item.name} ({item.id})</option>)}
          </select></label>
          {profile && <>
            <p>{t("grepmeshBrowser.folders", { folders: profile.read_roots?.join(", ") ?? "" })}</p>
            <p>{t("grepmeshBrowser.targets", { targets: profile.allowed_targets.join(", ") })}</p>
          </>}
          <button className="button primary" type="button" disabled={!profile || busy} onClick={enable}>{t("grepmeshBrowser.enable")}</button>
        </>}
      </>}
    </>}
  </section>;
}
