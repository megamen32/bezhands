# BezHands service names

The native installer exposes role names consistently across supported hosts.

| Role | Public service name | Legacy compatibility alias |
| --- | --- | --- |
| Full | \`bezhands-full.service\` | \`gptadmin-hub.service\` (rollback/reference alias through 1.2.8.1) |
| Client | \`bezhands-client.service\` | \`shellmcp.service\` (rollback/reference alias through 1.2.8.1) |
| Update | \`bezhands-update.service\` / \`bezhands-update.timer\` | \`gptadmin-auto-update.service\` / \`gptadmin-auto-update.timer\` |
| Scheduled update | \`bezhands-scheduled-update.service\` | \`gptadmin-scheduled-update.service\` |

Fresh native Linux installs create the BezHands names. Upgrades stop the previous role unit before writing the new unit and retain only a systemd alias, so no second instance is started and existing rollback references continue to resolve. The alias removal date is 1.2.8.1 after the native-first migration has completed. macOS and Windows installer names remain unchanged until their native installers are migrated in a separate source-only change.
