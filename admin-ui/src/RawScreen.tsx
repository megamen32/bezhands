import { t } from "./i18n";
import { useCallback, useEffect, useState } from "react";
import { ErrorNotice, PageHeader } from "./ui/Primitives";

export default function RawScreen() {
  const [data, setData] = useState<unknown>(null);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const load = useCallback(async (signal?: AbortSignal) => {
    setLoading(true); setError(null);
    try {
      const response = await fetch("/admin/api/overview?limit=160", { credentials: "same-origin", signal, headers: { Accept: "application/json" } });
      if (!response.ok) throw new Error(t("api.http-status", { status: response.status }));
      setData(await response.json());
    } catch (caught) {
      if ((caught as DOMException).name !== "AbortError") setError(caught instanceof Error ? caught.message : t("raw.load-failed"));
    } finally { if (!signal?.aborted) setLoading(false); }
  }, []);
  useEffect(() => { const controller = new AbortController(); void load(controller.signal); return () => controller.abort(); }, [load]);
  return <div className="page-shell">
    <PageHeader title={t("nav.technical-data")} description={t("raw.description")} actions={<button className="button secondary" type="button" onClick={() => void load()} disabled={loading}>{loading ? t("raw.refreshing") : t("operations.refresh")}</button>} />
    <ErrorNotice message={error} />
    <pre className="card raw-native-box">{data === null ? "—" : JSON.stringify(data, null, 2)}</pre>
  </div>;
}
