# Parity of the panel, MCP and the CLI

Owner's requirement (31.12.2026): «все что доступно в web должно быть доступно в
mcp/cli и наоборот. полный доступ это полный доступ.»

One row per action. `web` names the admin API route the panel calls, `mcp` the Hub
tool (with its `action`) and `cli` the command. A restricted, read-only or revoked
connection stays restricted on every surface: each surface authorizes the same
principal through the same Hub gate.

| Status | Meaning |
|---|---|
| `native` | A dedicated action on all three surfaces. |
| `bridge` | Reachable on every surface, but at least one goes through a generic call. |
| `generic` | The generic call itself. |
| `gap` | Not reachable on some surface; the note says why. |
| `local` | Not a Hub action: it runs on the machine where the command is typed or configures the calling AI client. |

The three generic calls:

- panel: «Выполнить вручную» (ToolsScreen) calls any Hub tool through `POST /admin/api/mcp/tool` with target `hub`;
- MCP: Hub tool `admin_api {method, path, query, body}` calls any `/admin/api/…` route of this Hub;
- CLI: `gptadmin full api METHOD "/admin/api/…?query" [--body JSON]` calls the same routes of the loopback Hub with the owner token and prints `{status, body}` (exit code 4 on HTTP ≥ 300).

`admin_api` opens nothing by itself: the called route decides, exactly as it does for the panel's own request. The owner token reaches every route; other connections reach only the routes that already admit them (a full connection bound to a profile is refused on most `/admin/api/…` routes by the Hub's existing rule, `clientHTTPPathAllowed`, and gains nothing here).

`tests/test_action_parity.py` discovers the panel routes from `admin-ui/src`, the
Hub tools and commands from [operation-surfaces.tsv](operation-surfaces.tsv), and
fails when one of them has no row, when a row's status does not match its cells, or
when the number of `bridge`, `gap` or `local` rows grows. A new action is added as a
row; port it natively to all three surfaces before lowering the limits in the test.

| action | web | mcp | cli | status | note |
|---|---|---|---|---|---|
| Machine screen and mouse lease | bridge | desktop_screen frame; desktop_screen take; desktop_screen click; desktop_screen release | bridge | bridge | Panel and `full api`: `POST /admin/api/mcp/tool`, `target: hub`, `name: desktop_screen`. Calls bypass the task journal as on `/mcp`. |
| Generic: call any Hub tool from the panel | POST /admin/api/mcp/tool | - | - | generic | ToolsScreen «Выполнить вручную», target `hub` or `control:hub`. |
| Generic: call any admin API route from MCP | - | admin_api | - | generic | The route authorizes the caller again, so a restricted connection gains nothing. |
| Generic: call any admin API route from the CLI | - | - | full api | generic | Loopback Hub, owner token, the route authorizes the caller again. |
| Connection inventory and revocation | GET /admin/api/clients | access_clients list;access_clients revoke | tokens | native | The panel revokes through /admin/api/clients/{id}. |
| Issue a connection token | POST /admin/api/mcp/issue-token | access_clients issue | issue-token\|token;mcp token | native | |
| Read a connection token value | GET /admin/api/mcp/tokens/{}/value | access_clients token | bridge | bridge | |
| Rotate a connection token | POST /admin/api/mcp/tokens/{}/rotate | bridge | bridge | bridge | |
| Rotate the OAuth signing key | POST /admin/api/auth/rotate-oauth | bridge | bridge | bridge | |
| Connection role | PUT /admin/api/client-roles/{} | access_clients set_role | bridge | bridge | |
| Connection tool switch | PUT /admin/api/client-tools/{} | access_clients set_tool | bridge | bridge | |
| Bind or unbind a connection profile | PUT /admin/api/client-bindings/{};DELETE /admin/api/client-bindings/{} | access_clients bind;access_clients unbind | bridge | bridge | |
| Connection access revisions (show, assign, undo) | GET /admin/api/client-access/{} | access_clients bind;access_clients unbind;bridge | full client-access show;full client-access assign;full client-access undo | bridge | MCP has no undo of a revision; admin_api reaches PUT /admin/api/client-access/{id}. |
| Who am I | bridge | access_clients whoami | bridge | bridge | |
| Bootstrap links | GET /admin/api/bootstrap-links;POST /admin/api/bootstrap-links | bridge | bridge | bridge | |
| Access profiles (list, get, create, update) | GET /admin/api/access-profiles | access_profiles list;access_profiles get;access_profiles create;access_profiles update | bridge | bridge | |
| Profile tree plan and apply | bridge | access_profiles plan_tree;access_profiles apply_tree | bridge | bridge | |
| Profile tool tree | bridge | access_profiles tool_tree | bridge | bridge | |
| Agent policy | bridge | agent_policy_get;agent_policy_set | bridge | bridge | |
| Status overview | GET /admin/api/overview | status | status;server status;client status;full status;full shellmcp status | native | |
| Diagnosis | GET /admin/api/diagnose | diagnose | doctor | native | |
| Connection diagnostics | bridge | bridge | auth-diagnose | bridge | No panel screen; admin_api GET /admin/api/connection-debug. |
| Operation inventory | GET /admin/api/operations | operations | bridge | bridge | |
| Audit log | GET /admin/api/audit | bridge | bridge | bridge | |
| Recent calls | GET /admin/api/calls | calls_recent | bridge | bridge | |
| Console | GET /admin/api/console | bridge | bridge | bridge | |
| Jobs list | GET /admin/api/jobs | bridge | bridge | bridge | |
| Job receipt | GET /admin/api/tasks/{} | job | bridge | bridge | |
| Task cancel and output | POST /admin/api/tasks/{}/cancel;POST /admin/api/tasks/{}/output | bridge | bridge | bridge | MCP cancels through the protocol method tasks/cancel, not a tool. |
| Machine registry and display names | GET /admin/api/machines;PUT /admin/api/machine-display | bridge | bridge | bridge | |
| Tombstones | bridge | agent_tombstones | bridge | bridge | |
| Pending servers and approvals | GET /admin/api/approvals;POST /admin/api/approvals/{} | pending;approve_pending_server | bridge | bridge | |
| Handover controls | GET /admin/api/handover;POST /admin/api/handover | bridge | bridge | bridge | Handover uses the same Hub authorization on all three surfaces. |
| Mesh commands | bridge | bridge | mesh-commands status;mesh-commands enable;mesh-commands disable | bridge | admin_api GET and POST /admin/api/mesh-commands. |
| Owner OAuth registration status | bridge | bridge | oauth-registration-status | bridge | |
| Registry cleanup (preview, run) | GET /admin/api/registry-maintenance;POST /admin/api/registry-maintenance | stale_cleanup_preview;stale_cleanup_run | bridge | bridge | |
| Hub self-update | POST /admin/api/update | bridge | update | bridge | |
| Server resources summary | POST /admin/api/servers/resources | bridge | bridge | bridge | |
| Control catalog | bridge | control_catalog | bridge | bridge | |
| Settings (schema, read, write) | GET /admin/api/settings | settings_schema;settings_get;settings_set | bridge | bridge | |
| Settings history and rollback | GET /admin/api/settings/history;POST /admin/api/settings/rollback | settings_history;settings_rollback | bridge | bridge | |
| Instruction sets (default and named) | GET /admin/api/instruction-sets | instruction_sets list;instruction_sets get;instruction_sets update | instructions show;instructions set-file;full instruction-set list;full instruction-set show;full instruction-set append | native | |
| Security policy | GET /admin/api/security/preset | bridge | security profile | bridge | The CLI writes GET/PUT /admin/api/security/profile. |
| Security environment | GET /admin/api/security/env | bridge | bridge | bridge | |
| Session heartbeat | POST /admin/api/security/heartbeat | - | - | gap | Browser session only (cookie keep-alive). |
| TOTP enrollment and verification | POST /admin/api/security/mfa/totp/enroll;POST /admin/api/security/mfa/totp/verify | bridge | bridge | bridge | |
| WebAuthn registration and login | POST /admin/api/security/mfa/webauthn/register/begin;POST /admin/api/security/mfa/webauthn/register/finish;GET /admin/api/security/mfa/webauthn/login | - | - | gap | Needs a browser authenticator. |
| Password re-authentication | POST /admin/api/security/reauth | - | - | gap | Browser session only (cookie sign-in). |
| Secrets | POST /admin/api/secrets | bridge | bridge | bridge | |
| Secret request and status | bridge | secret_request;secret_status | bridge | bridge | |
| Telemetry settings | GET /admin/api/telemetry | bridge | bridge | bridge | |
| GrepMesh Browser enrollment | GET /admin/api/plugins/grepmesh-browser | bridge | bridge | bridge | |
| Virtual MCP servers | GET /admin/api/virtual-mcps;PUT /admin/api/virtual-mcps/{} | bridge | bridge | bridge | |
| Proxy route | GET /admin/api/proxy-route;POST /admin/api/proxy-route/{} | bridge | full proxy-route status;full proxy-route install | bridge | |
| Child MCP servers of this Hub | POST /admin/api/mcp/manage | bridge | mcp add;mcp add (guided);mcp edit;mcp remove\|rm | bridge | The mcp_manage tool runs on shell targets, not on the Hub. |
| Webhook routes | GET /webhook-routes;PUT /webhook-routes/{};DELETE /webhook-routes/{} | webhook_routes_list;webhook_route_create;webhook_route_replace;webhook_route_delete | bridge | bridge | |
| Webhook job history | GET /admin/api/webhook-jobs;GET /admin/api/webhook-jobs/{} | webhook_job_get | bridge | bridge | |
| MCP resources of a target | POST /admin/api/mcp/resources/list;POST /admin/api/mcp/resources/read | bridge | bridge | bridge | resources/list and resources/read are protocol methods; admin_api reaches the panel routes. |
| Connection setup info | GET /admin/api/agents/connect-info;GET /admin/api/direct-mcp/pair-confirmation | bridge | bridge | bridge | |
| Discovery (targets, tools, schemas) | bridge | discover;schema;search | mcp list;mcp catalog;mcp status;mcp cat | bridge | |
| Code-mode routed call | bridge | exec;ro;expand | bridge | bridge | |
| Fleet shell execution | bridge | fleetExec | bridge | bridge | |
| Fleet file transfer | bridge | fleet_transfer;file_share create;file_share list;file_share upload_url;file_share download_url;file_share revoke | bridge | bridge | |
| Published ports | bridge | publish_port | bridge | bridge | |
| Exposed services | bridge | expose_service list;expose_service create;expose_service revoke | bridge | bridge | |
| Resource receipt | bridge | resource_receipt | bridge | bridge | |
| Node lifecycle (install, update, rollback, uninstall, join) | - | - | setup;uninstall;connect;direct setup;direct grant;direct revoke;full install;full update;full rollback;full uninstall;full join;full site-upgrade;full socket-prepare;full ui-publish;full grant issue;full shellmcp update;full shellmcp rollback | local | Root on that machine; the Hub cannot install a node. |
| Services of this machine | - | - | start;stop;restart;enable;disable;server start;server stop;server restart;logs;indicator hide;indicator show;indicator status | local | |
| Auto-update timer | - | - | auto-update\|autoupdate status;auto-update\|autoupdate enable;auto-update\|autoupdate disable;auto-update\|autoupdate run;full autoupdate status;full autoupdate enable;full autoupdate disable;full autoupdate run | local | |
| Backup of local state | - | - | backup create;backup verify;backup restore | local | |
| Local ShellMCP transport and addresses | - | - | config shellmcp\|config-shell\|config-shellmcp;security bearer;rotate;port;set-url;urls;version;instructions path;notice-place install;notice-place status;tunnel status;tunnel enable;tunnel disable;tunnel logs | local | |
| AI client configuration on this machine | - | - | connect-mcp\|mcp-connect;mcp connect\|self-install\|install-self;mcp sync;mcp export;mcp import;mcp install;mcp render;mcp extension-validate\|validate-extension;pair;invite | local | |
