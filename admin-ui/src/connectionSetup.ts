/** Ready-made settings for the programs people connect most, so nobody has to translate one format into another. */
export type SetupProgram = "claude-code" | "codex" | "other";

export const setupPrograms: readonly { id: SetupProgram; label: string; hint: string }[] = [
  { id: "claude-code", label: "Claude Code", hint: "Выполните команду в терминале, потом перезапустите Claude Code." },
  { id: "codex", label: "Codex", hint: "Допишите в конец файла ~/.codex/config.toml и перезапустите Codex." },
  { id: "other", label: "Другая", hint: "Вставьте в настройки MCP вашей программы, часто это файл mcp.json, и перезапустите её." },
];

export function connectionSetup(program: SetupProgram, url: string, token: string): string {
  const authorization = `Bearer ${token}`;
  if (program === "claude-code") return `claude mcp add --transport http bezhands ${url} --header "Authorization: ${authorization}"`;
  if (program === "codex") return `[mcp_servers.bezhands]\nurl = "${url}"\n\n[mcp_servers.bezhands.http_headers]\nAuthorization = "${authorization}"\n`;
  return JSON.stringify({ mcpServers: { bezhands: { type: "http", url, headers: { Authorization: authorization } } } }, null, 2);
}
