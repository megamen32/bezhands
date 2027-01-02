# Linux native service names

The native \`bezhands setup\` installer uses the same role names in service
status and unit files. macOS, Windows, and separately managed
\`gptadmin-node@…\` instances are unchanged.

| Purpose | Current unit | Previous name (alias in 1281) |
| --- | --- | --- |
| Full | \`bezhands-full.service\` | \`gptadmin-hub.service\` |
| Client | \`bezhands-client.service\` | \`shellmcp.service\` |
| On-demand update | \`bezhands-update.service\` | \`gptadmin-auto-update.service\` |
| Update timer | \`bezhands-update.timer\` | \`gptadmin-auto-update.timer\` |
| Scheduled update | \`bezhands-scheduled-update.service\` | \`gptadmin-scheduled-update.service\` |

An upgrade with the native installer stops the old timer before the role and
does not leave an independently enabled old unit behind. The legacy names
resolve to the new units; they are not second instances. If the candidate
fails to start or prove health, the installer stops it before restoring
the old files and service. Use \`bezhands status\` to see the installed name.

The previous Full and Client unit templates are frozen until removal in
1282. The native installer’s temporary migration aliases expire at the same
boundary (`REMOVE_AFTER` marker in the migration adapter).
