import { locale, t } from "./i18n";
import { useEffect, useState } from "react";
import { getPairConfirmation, type PairConfirmation } from "./api";

export default function PairConfirmationPanel({ revision }: { revision: number }) {
  const [open, setOpen] = useState(false);
  const [reload, setReload] = useState(0);
  const [state, setState] = useState<PairConfirmation | string>(t("pairConfirmation.loading"));

  useEffect(() => {
    if (!open) return;
    const controller = new AbortController();
    let timer: number | undefined;
    const started = Date.now();
    setState(t("pairConfirmation.loading"));
    getPairConfirmation(controller.signal).then(pair => {
      if (controller.signal.aborted) return;
      if (!pair) {
        setState(t("pairConfirmation.this-node-has-no-active"));
        return;
      }
      // Use the host's clock for validity, allowing for the full request time.
      const deadline = started + (pair.expires_ms - pair.now_ms);
      const expire = () => {
        const remaining = deadline - Date.now();
        if (remaining <= 0) setState(t("pairConfirmation.the-verification-expired-request-a"));
        else timer = window.setTimeout(expire, Math.min(remaining, 2147483647));
      };
      setState(pair);
      expire();
    }).catch(() => {
      if (!controller.signal.aborted) setState(t("pairConfirmation.could-not-retrieve-the-verification"));
    });
    return () => {
      controller.abort();
      window.clearTimeout(timer);
    };
  }, [open, revision, reload]);

  return <details className="v2-card" onToggle={event => {
    setOpen(event.currentTarget.open);
    if (!event.currentTarget.open) setState(t("pairConfirmation.loading"));
  }}>
    <summary>{t("pairConfirmation.verify-three-words-to-link")}</summary>
    <div role="status" style={{ overflowWrap: "anywhere" }}>
      {typeof state === "string" ? <p>{state}</p> : <>
        <p>{t("pairConfirmation.request-from") + " "}<bdi>{state.peer}</bdi>{" " + t("pairConfirmation.for") + " "}<strong><bdi>{state.target}</bdi></strong></p>
        <h2 dir="ltr">{state.words.map((word, index) => <span key={index}>{index > 0 && " · "}<bdi>{word}</bdi></span>)}</h2>
        <p>{t("pairConfirmation.requested-tools") + " "}{state.tools.length === 0 ? t("pairConfirmation.none") : state.tools.map((tool, index) =>
          <span key={index}>{index > 0 && ", "}<bdi>{tool}</bdi></span>)}</p>
        <p>{t("pairConfirmation.expires") + " "}<time dateTime={new Date(state.expires_ms).toISOString()}>{new Date(state.expires_ms).toLocaleString(locale())}</time></p>
        <p className="v2-muted">{t("pairConfirmation.compare-the-words-in-order")}</p>
      </>}
    </div>
    <button className="v2-text-button" type="button" onClick={() => setReload(value => value + 1)}>{t("pairConfirmation.refresh-request")}</button>
  </details>;
}
