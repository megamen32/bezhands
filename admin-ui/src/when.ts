import { locale, t } from "./i18n";
const units: [Intl.RelativeTimeFormatUnit, number][] = [["day", 86_400_000], ["hour", 3_600_000], ["minute", 60_000]];

/** "5 минут назад", "вчера"; after a week the date itself says more. */
export function ago(at: number, now = Date.now()): string {
  const passed = now - at;
  if (passed < 60_000) return t("time.just-now");
  if (passed > 7 * 86_400_000) return new Intl.DateTimeFormat(locale(), { day: "numeric", month: "long", ...(passed > 300 * 86_400_000 ? { year: "numeric" } : {}) }).format(at);
  const [unit, size] = units.find(([, length]) => passed >= length)!;
  return new Intl.RelativeTimeFormat(locale(), { numeric: "auto" }).format(-Math.floor(passed / size), unit);
}

export function exactTime(at: number): string {
  return new Intl.DateTimeFormat(locale(), { dateStyle: "long", timeStyle: "short" }).format(at);
}
