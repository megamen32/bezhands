import { number, t } from "./i18n";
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
  return <article className="ov3-stat" aria-label={t("commandsStat.commands")}>
    <span className="ov3-stat-label">{t("commandsStat.commands") + " "}<span className="ov3-stat-period">{caption}</span></span>
    <strong className={`ov3-stat-number ${stat ? "" : "is-empty"}`}>{stat ? `${number(stat.count)}${stat.more ? "+" : ""}` : failed ? t("commandsStat.no-data") : t("commandsStat.counting")}</strong>
    {stat && <span className="ov3-stat-context">{stat.failed > 0 ? <a href="#calls?failed=1">{t("commandsStat.failed") + " "}{number(stat.failed)}{stat.more ? " " + t("commandsStat.from-the-most-recent") + " " + number(page) : ""}</a> : stat.count ? t("commandsStat.no-errors") : t("commandsStat.no-commands-have-run")}</span>}
    <a className="ov3-stat-context" href="#calls">{t("commandsStat.open-log")}</a>
  </article>;
}
