import { useEffect, useState } from "react";

type Status = { installed: boolean; version?: string };
type Release = { version: string; digest: string; size: number };
const endpoint = "/admin/api/modules/cloudos";

async function request<T>(suffix = "", init?: RequestInit): Promise<T> {
  const response = await fetch(endpoint + suffix, init);
  const data = await response.json().catch(() => null);
  if (!response.ok || !data) {
    throw new Error(data?.detail ?? "Не удалось связаться с модулем Cloud OS.");
  }
  return data as T;
}

function readStatus(value: Status): Status {
  if (typeof value.installed !== "boolean" ||
      (value.installed && (typeof value.version !== "string" || !value.version))) {
    throw new Error("Панель не получила состояние Cloud OS.");
  }
  return value;
}

export default function CloudOSModule() {
  const [status, setStatus] = useState<Status>();
  const [busy, setBusy] = useState("Проверяем…");
  const [error, setError] = useState("");

  async function load(signal?: AbortSignal) {
    setBusy("Проверяем…");
    setError("");
    try {
      setStatus(readStatus(await request<Status>("", { signal })));
    } catch (reason) {
      if (!signal?.aborted) setError((reason as Error).message);
    } finally {
      if (!signal?.aborted) setBusy("");
    }
  }

  useEffect(() => {
    const controller = new AbortController();
    void load(controller.signal);
    return () => controller.abort();
  }, []);

  async function change(method: "PUT" | "DELETE") {
    if (method === "DELETE" && !window.confirm("Удалить модуль Cloud OS с этого узла?")) return;
    setBusy(method === "DELETE" ? "Удаляем…" : "Загружаем и проверяем выпуск…");
    setError("");
    try {
      const release = method === "PUT" ? await request<Release>("?release=latest") : undefined;
      const updated = await request<Status>("", {
        method,
        ...(release ? { headers: { "Content-Type": "application/json" }, body: JSON.stringify(release) } : {}),
      });
      setStatus(readStatus(updated));
    } catch (reason) {
      setError((reason as Error).message);
      // A response can be lost after publication. Read the actual state;
      // do not silently repeat a write or claim the old version is active.
      setStatus(await request<Status>().then(readStatus).catch(() => undefined));
    } finally {
      setBusy("");
    }
  }

  return <section className="card" aria-labelledby="cloudos-heading">
    <h2 id="cloudos-heading">Cloud OS</h2>
    <p>Дополнительный рабочий стол. Устанавливается отдельно на этом узле.</p>
    {status && <p>{status.installed ? \`Установлена версия \${status.version}\` : "Не установлен"}</p>}
    {busy && <p role="status">{busy}</p>}
    {error && <p role="alert">{error}</p>}
    {status ? <div className="toolbar">
      <button className="button primary" type="button" disabled={Boolean(busy)} onClick={() => void change("PUT")}>
        {status.installed ? "Обновить" : "Установить"}
      </button>
      {status.installed && <>
        <a className="button" href="/cloudos/">Открыть Cloud OS</a>
        <button className="button" type="button" disabled={Boolean(busy)} onClick={() => void change("DELETE")}>Удалить</button>
      </>}
    </div> : !busy && <button className="button" type="button" onClick={() => void load()}>Проверить ещё раз</button>}
  </section>;
}
