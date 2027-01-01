import { t } from "./i18n";
/** Ready-made settings for the programs people connect most, so nobody has to translate one format into another. */
export type SetupProgram = "claude-code" | "codex" | "opencode" | "other";

export const setupPrograms: readonly { id: SetupProgram; label: string; hint: string }[] = [
  { id: "claude-code", label: "Claude Code", get hint() { return t("setup.run-the-command-in-a"); } },
  { id: "codex", label: "Codex", get hint() { return t("setup.append-this-to-codex-config"); } },
  { id: "opencode", label: "OpenCode", get hint() { return t("setup.add-the-mcp-section-to"); } },
  { id: "other", get label() { return t("setup.other"); }, get hint() { return t("setup.paste-this-into-your-application"); } },
];

export function connectionSetup(program: SetupProgram, url: string, token: string): string {
  const authorization = `Bearer ${token}`;
  if (program === "claude-code") {
    return ["claude", "mcp", "add", "--transport", "http", "bezhands", url, "--header", `"Authorization: ${authorization}"`].join(" ");
  }
  if (program === "codex") return `[mcp_servers.bezhands]\nurl = "${url}"\n\n[mcp_servers.bezhands.http_headers]\nAuthorization = "${authorization}"\n`;
  if (program === "opencode") return JSON.stringify({ mcp: { bezhands: { type: "remote", url, enabled: true, headers: { Authorization: authorization } } } }, null, 2);
  return JSON.stringify({ mcpServers: { bezhands: { type: "http", url, headers: { Authorization: authorization } } } }, null, 2);
}
