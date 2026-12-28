import { useEffect, useState } from "react";
import { readCalls } from "./calls";

const page = 100;

/** The machines keep the calls themselves, so this tile asks them once a minute, apart from the rest of the page. */
export default function CommandsStat({ duration, caption }: { duration: number; caption: string }) {
  const [stat, setStat] = useState<{ count: number; failed: number; more: boolean } | null>(null);
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    const controller = new AbortController();
    const load = () => readCalls({}, { limit: page, since: Date.now() - duration, signal: controller.signal })
      .then(({ calls = [], next_cursor }) => { setFailed(false); setStat({ count: calls.length, failed: calls.filter((call) => call.state === "failed").length, more: !!next_cursor }); })
      .catch((caught: Error) => { if (caught.name !== "AbortError") setFailed(true); });
    void load();
    const timer = window.setInterval(() => void load(), 60_000);
    return () => { controller.abort(); window.clearInterval(timer); };
  }, [duration]);
  return <article className="ov3-stat" aria-label="Команды">
    <span className="ov3-stat-label">Команды <span className="ov3-stat-period">{caption}</span></span>
    <strong className={`ov3-stat-number ${stat ? "" : "is-empty"}`}>{stat ? `${stat.count}${stat.more ? "+" : ""}` : failed ? "нет данных" : "считаю…"}</strong>
    {stat && <span className="ov3-stat-context">{stat.failed > 0 ? <a href="#calls?failed=1">С ошибкой: {stat.failed}{stat.more ? " из последних " + page : ""}</a> : stat.count ? "Без ошибок" : "Никто ничего не запускал"}</span>}
    <a className="ov3-stat-context" href="#calls">Открыть журнал</a>
  </article>;
}
