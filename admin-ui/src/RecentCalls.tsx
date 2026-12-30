import { displayError, t } from "./i18n";
import { useEffect, useState } from "react";
import { callerOf, callStates, callsQuery, filterFromHash, outcomeClass, readCalls, type Call, type CallsFilter } from "./calls";
import { ago, exactTime } from "./when";

/** What a connection or a machine has been doing lately, with a way to its whole journal. */
export default function RecentCalls({ filter, all }: { filter: Partial<CallsFilter>; all: string }) {
  const key = callsQuery(filter).toString();
  const [calls, setCalls] = useState<Call[] | null>(null);
  const [error, setError] = useState("");
  useEffect(() => {
    const controller = new AbortController();
    setCalls(null); setError("");
    readCalls(filterFromHash("#calls?" + key), { limit: 5, signal: controller.signal })
      .then((page) => { if (!controller.signal.aborted) setCalls(page.calls ?? []); })
      .catch((failure: Error) => { if (!controller.signal.aborted) setError(displayError(failure, t("recentCalls.could-not-read-the-command-log-2"))); });
    return () => controller.abort();
  }, [key]);
  return <div className="v2-card v2-recent-calls"><div className="v2-card-heading"><h3>{t("recentCalls.recent-commands")}</h3><a href={`#calls?${key}`}>{all} →</a></div>
    {error ? <p className="v2-muted">{t("recentCalls.could-not-read-the-command") + " "}{error}</p> : !calls ? <p className="v2-muted">{t("recentCalls.reading-the-log")}</p> : !calls.length ? <p className="v2-muted">{t("recentCalls.no-commands-yet")}</p>
      : <ul>{calls.map((call) => <li key={call.machine + call.id}>
        <span className={"activity-dot " + outcomeClass(call)} title={callStates[call.state] ?? call.state} /><code>{call.tool === "shell_exec" ? call.request : call.tool}</code>
        <small>{call.state === "failed" && <strong className="is-failed">{t("recentCalls.error")}{call.exit_code ? t("recentCalls.code", { v0: call.exit_code }) : ""} · </strong>}{filter.machine ? callerOf(call) : call.machine_title || call.machine} · <time title={exactTime(call.at)}>{ago(call.at)}</time></small></li>)}</ul>}
  </div>;
}
