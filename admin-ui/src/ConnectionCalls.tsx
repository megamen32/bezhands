import { useEffect, useState } from "react";
import { callStates, callsQuery, outcomeClass, readCalls, type Call } from "./calls";
import { ago, exactTime } from "./when";

/** What this connection has been doing lately, with a way to its whole journal. */
export default function ConnectionCalls({ id }: { id: string }) {
  const [calls, setCalls] = useState<Call[] | null>(null);
  const [error, setError] = useState("");
  useEffect(() => {
    const controller = new AbortController();
    setCalls(null); setError("");
    readCalls({ connection: id }, { limit: 5, signal: controller.signal })
      .then((page) => { if (!controller.signal.aborted) setCalls(page.calls ?? []); })
      .catch((failure: Error) => { if (!controller.signal.aborted) setError(failure.message); });
    return () => controller.abort();
  }, [id]);
  return <div className="v2-card v2-recent-calls"><div className="v2-card-heading"><h3>Последние команды</h3><a href={`#calls?${callsQuery({ connection: id })}`}>Все команды этого подключения →</a></div>
    {error ? <p className="v2-muted">Журнал команд не прочитан: {error}</p> : !calls ? <p className="v2-muted">Читаю журнал…</p> : !calls.length ? <p className="v2-muted">Команд пока не было.</p>
      : <ul>{calls.map((call) => <li key={call.machine + call.id}>
        <span className={"activity-dot " + outcomeClass(call)} title={callStates[call.state] ?? call.state} /><code>{call.request || call.tool}</code>
        <small>{call.machine} · <time title={exactTime(call.at)}>{ago(call.at)}</time></small></li>)}</ul>}
  </div>;
}
