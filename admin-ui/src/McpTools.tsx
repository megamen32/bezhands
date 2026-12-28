import { useState } from "react";
import { adminMcpAttachRequest } from "./api";
import { plural } from "./ui/format";

export type McpTool = { name: string; description?: string };

export function McpToolList({ tools }: { tools: readonly McpTool[] }) {
  return <ul className="mcp-tool-list">{tools.map((tool) => <li key={tool.name}><code>{tool.name}</code>{tool.description && <span>{tool.description}</span>}</li>)}</ul>;
}

/** The machine is asked for the tools only when the owner opens the list. */
export default function McpTools({ target, mcp, count }: { target: string; mcp: string; count?: number }) {
  const [tools, setTools] = useState<McpTool[] | null>(null);
  const [failed, setFailed] = useState(false);
  async function load() {
    setFailed(false);
    try { setTools((await adminMcpAttachRequest<{ response: { tools: McpTool[] } }>({ action: "tools", target, ref: mcp })).response.tools); }
    catch { setFailed(true); }
  }
  const known = tools?.length ?? count;
  return <details className="mcp-tools" onToggle={(event) => { if (event.currentTarget.open && !tools) void load(); }}>
    <summary>{known === undefined ? "Инструменты" : plural(known, "инструмент", "инструмента", "инструментов")}</summary>
    {tools ? tools.length ? <McpToolList tools={tools} /> : <p className="v2-muted">Этот MCP не дал ни одного инструмента.</p>
      : failed ? <p className="v2-muted">Машина не ответила. <button type="button" className="v2-text-button" onClick={() => void load()}>Ещё раз</button></p> : <p className="v2-muted">Спрашиваю машину…</p>}
  </details>;
}
