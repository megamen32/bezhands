import { locale, t } from "./i18n";
import { useCallback, useEffect, useState } from "react";
import type { ProxyRouteAction, ProxyRouteProfile, ProxyRouteScreenProps, ProxyRouteState } from "./api";
import { ErrorNotice, PageHeader, StatusBadge } from "./ui/Primitives";

function serviceLabel(value: ProxyRouteState["runtime"]["service_state"]): string {
  switch (value) {
    case "active": return t("proxyRoute.active");
    case "inactive": return t("proxyRoute.stopped");
    case "failed": return t("format.error");
    default: return t("format.unknown");
  }
}

function listenerLabel(value: ProxyRouteState["runtime"]["listener_state"]): string {
  switch (value) {
    case "listening": return t("proxyRoute.listening");
    case "closed": return t("proxyRoute.closed");
    default: return t("format.unknown");
  }
}

function pathLabel(value: boolean | null): string {
  if (value === true) return t("proxyRoute.path-confirmed");
  if (value === false) return t("proxyRoute.path-unconfirmed");
  return t("proxyRoute.path-unknown");
}

function formatTime(value: string | null): string {
  if (!value) return t("proxyRoute.unchecked");
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString(locale());
}

export default function ProxyRouteScreen({ load, save, action }: ProxyRouteScreenProps) {
  const [state, setState] = useState<ProxyRouteState | null>(null);
  const [desiredState, setDesiredState] = useState<ProxyRouteProfile["desired_state"]>("disabled");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);

  const refresh = useCallback(async () => {
    setBusy(true);
    setError(null);
    try {
      const next = await load();
      setState(next);
      setDesiredState(next.profile.desired_state);
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : t("proxyRoute.load-failed"));
    } finally {
      setBusy(false);
    }
  }, [load]);

  useEffect(() => { void refresh(); }, [refresh]);

  const refreshAfterMutation = async (mutationState: ProxyRouteState, pendingNotice: string): Promise<boolean> => {
    setState(mutationState);
    setDesiredState(mutationState.profile.desired_state);
    setNotice(pendingNotice);
    try {
      const current = await load();
      setState(current);
      setDesiredState(current.profile.desired_state);
      return true;
    } catch {
      setError(t("proxyRoute.readback-failed"));
      return false;
    }
  };

  const recoverAfterRejectedMutation = async () => {
    setNotice(t("proxyRoute.waiting-readback"));
    try {
      const current = await load();
      setState(current);
      setDesiredState(current.profile.desired_state);
      setError(t("proxyRoute.current-unknown"));
      setNotice(t("proxyRoute.current-unconfirmed"));
    } catch {
      if (state) {
        setState({
          ...state,
          runtime: { ...state.runtime, service_state: "unknown", listener_state: "unknown" },
        });
      }
      setError(t("proxyRoute.no-readback"));
      setNotice(t("proxyRoute.stale-probe"));
    }
  };

  const runAction = async (operation: ProxyRouteAction) => {
    setBusy(true);
    setError(null);
    setNotice(null);
    try {
      const next = await action(operation);
      const pendingNotice = operation === "probe" ? t("proxyRoute.probe-wait") : t("proxyRoute.action-wait");
      if (await refreshAfterMutation(next, pendingNotice)) {
        setNotice(operation === "probe" ? t("proxyRoute.probe-completed") : t("proxyRoute.refreshed"));
      }
    } catch {
      await recoverAfterRejectedMutation();
    } finally {
      setBusy(false);
    }
  };

  const saveProfile = async () => {
    if (!state) return;
    setBusy(true);
    setError(null);
    setNotice(null);
    try {
      const next = await save({ ...state.profile, desired_state: desiredState });
      if (await refreshAfterMutation(next, t("proxyRoute.save-wait"))) {
        setNotice(t("proxyRoute.desired-saved"));
      }
    } catch {
      await recoverAfterRejectedMutation();
    } finally {
      setBusy(false);
    }
  };

  const probe = state?.runtime.last_probe;
  return <div className="page-shell">
    <PageHeader title={t("nav.proxy-route")} description={t("proxyRoute.description")} actions={<StatusBadge state={error ? "error" : state?.runtime.service_state === "active" ? "ready" : "neutral"}>{busy ? t("proxyRoute.busy") : state ? serviceLabel(state.runtime.service_state) : t("secrets.loading")}</StatusBadge>} />
    <ErrorNotice message={error} />
    {notice && <div className="state-panel card standalone-state compact-notice" role="status">{notice}</div>}
    {!state ? <section className="card compact-empty"><strong>{t("proxyRoute.unavailable")}</strong><span>{t("proxyRoute.unavailable-hint")}</span><button className="button secondary" type="button" disabled={busy} onClick={() => void refresh()}>{t("proxyRoute.reload")}</button></section> : <>
      <section className="card">
        <div className="card-heading"><div><h2>{t("proxyRoute.route", { from: state.profile.consumer, to: state.profile.exit })}</h2></div><StatusBadge state={state.runtime.listener_state === "listening" ? "ready" : state.runtime.listener_state === "closed" ? "neutral" : "error"}>{listenerLabel(state.runtime.listener_state)}</StatusBadge></div>
        <dl className="proxy-route-details">
          <div><dt>{t("proxyRoute.exit")}</dt><dd><code>{state.profile.exit}</code></dd></div>
          <div><dt>{t("proxyRoute.listener")}</dt><dd><code>{state.profile.listener.bind_address}:{state.profile.listener.port}</code></dd></div>
          <div><dt>{t("proxyRoute.ssh-profile")}</dt><dd><code>{state.profile.ssh_identity_ref}</code></dd></div>
          <div><dt>{t("proxyRoute.profile")}</dt><dd>{state.runtime.profile_saved ? t("proxyRoute.saved") : t("proxyRoute.unsaved")}</dd></div>
          <div><dt>{t("proxyRoute.service")}</dt><dd>{serviceLabel(state.runtime.service_state)}</dd></div>
        </dl>
        <label className="proxy-route-desired"><span>{t("proxyRoute.desired")}</span><select value={desiredState} disabled={busy} onChange={(event) => setDesiredState(event.target.value as ProxyRouteProfile["desired_state"])}><option value="disabled">{t("proxyRoute.disabled")}</option><option value="enabled">{t("proxyRoute.enabled")}</option></select></label>
        <div className="row-actions proxy-route-actions">
          <button className="button secondary" type="button" disabled={busy || (state.runtime.profile_saved && desiredState === state.profile.desired_state)} onClick={() => void saveProfile()}>{t("proxyRoute.save")}</button>
          <button className="button primary" type="button" disabled={busy} onClick={() => void runAction("enable")}>{t("proxyRoute.enable")}</button>
          <button className="button secondary" type="button" disabled={busy} onClick={() => void runAction("disable")}>{t("proxyRoute.disable")}</button>
          <button className="button secondary" type="button" disabled={busy} onClick={() => void runAction("reconcile")}>{t("proxyRoute.reconcile")}</button>
          <button className="button secondary" type="button" disabled={busy} onClick={() => void runAction("probe")}>{t("proxyRoute.check")}</button>
        </div>
        <p className="muted-help">{t("proxyRoute.actions-help")}</p>
      </section>
      <section className="card proxy-route-probe">
        <div className="card-heading"><div><h2>{t("proxyRoute.actual-exit")}</h2></div><StatusBadge state={probe?.server44_path_verified === true ? "ready" : probe?.server44_path_verified === false ? "error" : "neutral"}>{probe ? pathLabel(probe.server44_path_verified) : t("proxyRoute.not-checked")}</StatusBadge></div>
        <p className="muted-help">{formatTime(probe?.checked_at ?? null)}</p>
        {probe ? <dl className="proxy-route-details">
          <div><dt>{t("proxyRoute.direct-exit")}</dt><dd>{probe.direct_exit_ip ?? t("proxyRoute.missing-ip")}</dd></div>
          <div><dt>{t("proxyRoute.proxy-exit")}</dt><dd>{probe.proxy_exit_ip ?? t("proxyRoute.missing-ip")}</dd></div>
          <div className="proxy-route-diagnostic"><dt>{t("proxyRoute.connection-check")}</dt><dd>{probe.server44_path_reason ? <code>{probe.server44_path_reason}</code> : (probe.server44_path_verified === true ? t("proxyRoute.confirmed") : probe.server44_path_verified === false ? t("proxyRoute.unconfirmed") : t("proxyRoute.no-evidence"))}</dd></div>
          <div><dt>{t("proxyRoute.result")}</dt><dd>{probe.state === "pass" ? t("proxyRoute.passed") : probe.state === "fail" ? t("proxyRoute.failed") : t("format.unknown")}</dd></div>
        </dl> : <div className="compact-empty"><strong>{t("proxyRoute.no-probe")}</strong><span>{t("proxyRoute.probe-hint")}</span></div>}
      </section>
    </>}
  </div>;
}
