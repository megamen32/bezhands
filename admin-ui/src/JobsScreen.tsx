import { t } from "./i18n";
import { useState } from "react";
import TaskList from "./TaskList";
import type { CompactTaskFilters, TaskBucket } from "./compactTasks";
import { PageHeader } from "./ui/Primitives";
function jobViewTarget() {
  const query = new URLSearchParams(window.location.hash.split("?")[1] ?? "");
  const bucket = query.get("bucket");
  const filters: CompactTaskFilters = {
    ...(query.get("machine_id") ? { machine_id: query.get("machine_id")! } : {}),
    ...(query.get("pid") ? { pid: query.get("pid")! } : {}),
    ...(query.get("client_id") ? { client_id: query.get("client_id")! } : {}),
    ...(query.get("target") || query.get("server_id") ? { target: (query.get("target") || query.get("server_id"))! } : {}),
    ...(bucket && ["all", "active", "queued", "history"].includes(bucket) ? { bucket: bucket as TaskBucket } : {}),
  };
  return { filters, taskId: query.get("task_id") || query.get("job_id") || "" };
}
export default function JobsScreen() {
  const [deepLink] = useState(jobViewTarget);
  return <div className="page-shell"><PageHeader title={t("nav.tasks")} description={t("jobs.description")} />
    {deepLink.filters.target && <p className="muted-help">{t("jobs.target-history")} <code>{deepLink.filters.target}</code>.</p>}
    <TaskList initialFilters={deepLink.filters} initialTaskId={deepLink.taskId} />
  </div>;
}
