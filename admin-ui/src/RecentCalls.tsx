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
      .catch((failure: Error) => { if (!controller.signal.aborted) setError(failure.message); });
    return () => controller.abort();
  }, [key]);
  return <div className="v2-card v2-recent-calls"><div className="v2-card-heading"><h3>Последние команды</h3><a href={`#calls?${key}`}>{all} →</a></div>
    {error ? <p className="v2-muted">Журнал команд не прочитан: {error}</p> : !calls ? <p className="v2-muted">Читаю журнал…</p> : !calls.length ? <p className="v2-muted">Команд пока не было.</p>
      : <ul>{calls.map((call) => <li key={call.machine + call.id}>
        <span className={"activity-dot " + outcomeClass(call)} title={callStates[call.state] ?? call.state} /><code>{call.tool === "shell_exec" ? call.request : call.tool}</code>
        <small>{call.state === "failed" && <strong className="is-failed">Ошибка{call.exit_code ? `, код ${call.exit_code}` : ""} · </strong>}{filter.machine ? callerOf(call) : call.machine_title || call.machine} · <time title={exactTime(call.at)}>{ago(call.at)}</time></small></li>)}</ul>}
  </div>;
}
