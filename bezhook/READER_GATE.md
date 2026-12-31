# Isolated reader FRP gate

This is the operator setup for the reader namespace, not a step for CLI users.
It uses a separate FRPS instance, not the fleet server. From `bezhook/`, build
the reader-only relay from the pinned FRP 0.64.0 Go module and start the gate first:

```sh
go build -o reader-gate ./cmd/reader-gate
python3 build_reader_frps.py ./reader-frps
./reader-gate -port 26472 -bandwidth-mb 1
# In a separate process, with a file-descriptor ceiling appropriate to the host:
ulimit -n 4096
./reader-frps -c reader-frps.toml
```

The build script disables both pre-opening and replenishing idle work sockets
on this relay. The control connection stays open; each new work connection is
requested only when needed. Otherwise the edge can expire an unused socket
before the first request, even with a nominal pool size of zero. Keep the stock
client, fleet server and Go module cache unchanged. The initial transport check
runs inside each connection's handler, so a new reader joining does not hold up
another reader. Named HTTP connections also check `NewUserConn` before taking
a work socket and close at the gate's absolute deadline, even if the CLI has
stalled. Recheck `server/control.go`, `server/service.go` and
`server/proxy/http.go` before updating FRP. Do not substitute stock FRPS for
the reader relay: it does not call this HTTP plugin hook.

The gate, FRPS WebSocket listener and HTTP vhost listen only on loopback,
respectively ports 26472, 26470 and 26471. `transport.tcpMux = false` is
mandatory on the server and all clients. The ingress operator must terminate
verified TLS at `became.bezrabotnyi.com:443`, forward the FRP WebSocket path
`/~!frp` to 26470, and forward reader HTTP hosts to 26471. Never expose these
loopback ports directly; loopback processes are trusted to call the plugin.

Run the central gate on Linux. For a service with a read-only filesystem,
set `StateDirectory=bezhands-reader-gate` and `StateDirectoryMode=0700` in
its systemd service. The command uses `-state-dir` first, then the first
`STATE_DIRECTORY` entry, then `bezhook/reader-gate` under the user's config
directory. Preserve `leases.json` across upgrades and keep `leases.lock` in
that directory. A second writer or an invalid snapshot must stop startup.
Only derived identities and hashed run references are stored. Never delete
the snapshot to clear an occupied name.

**Required for public use:** apply [the ingress limits](reader-ingress.conf)
before accepting connections. Merge the zones into nginx's `http` block and the
location into the existing TLS server. All control and work sockets from a source
share 64 connections and 20 starts/s (burst 40), independent of reader keys.
Only the edge sees the peer address; FRPS sees loopback. Use the actual peer IP,
not a client-supplied header. Also cap the wildcard HTTP site by `$host` (32
connections per host on the hosted service). Size these limits below the relay
capacity. Users behind one NAT share a budget. This is not a per-person quota
or a guarantee against aggregate load from many networks.

Each login gets a new random 256-bit RunID; reconnects receive a new one even
if the client supplies an old one. It is a bearer capability. Suppress FRPS and
FRPC output, including error output, because stock FRP logs RunIDs; the sample
discards FRPS logs. Disable dashboards and do not collect plugin bodies or
capabilities in ingress logs, traces or metrics. FRPC must verify the ingress
certificate. This sample does not configure ingress, TLS or client log sinks.

Only one named proxy per reader control is admissible (HTTP or, for the
TLS-only partition below, HTTPS). The server enforces
the configured per-proxy bandwidth (default 1 MiB/s, configurable from 1 to
100). The reader relay uses no spare work connections and caps ports. The process file
descriptor ceiling above bounds the instance; set an appropriate service-manager
limit in deployment. If the gate is down, logins, registrations and new work
connections fail closed. Already opened named streams keep their deadline.

## Rolling out reader-chosen names (BezHook 0.3.0)

Use **one gate for the entire `t.became.bezrabotnyi.com` namespace**. All
relay plugin calls must reach that same writer over trusted private transport.
Never expose the plugin port or start a separate grant authority per gateway.
The sample uses loopback. Keep the existing TLS host and WebSocket entry.

1. Inventory fixed names and existing routes before rollout. Reserve them in
   the gate with `-reserved docs,downloads` (replace these examples with the
   actual lowercase labels). Never infer that a name is unused from the absence of a connection.
   Keep the existing derived `u-*` addresses and their reader identities intact.
2. Deploy the gate, then the pinned relay with **all** operations in
   `reader-frps.toml`. Verify an existing derived address before accepting new
   names. A chosen name is granted only on successful `NewProxy`, not on login.
3. Only after that, replace the derived-only check in the wildcard TLS vhost
   with the single-label check below. Keep SNI matching, existing host limits,
   cookie isolation, header filtering and the `127.0.0.1:26471` upstream. The
   regex validates syntax only; the gate decides ownership. Do not fall back
   to fleet routes when a name is unknown.

   ```nginx
   if ($host !~ "^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.t\.became\.bezrabotnyi\.com$") { return 404; }
   if ($ssl_server_name != $host) { return 421; }
   ```

4. Test nginx configuration, then verify the exact HTTPS body, competing
   registrations, stop and reclaim. To roll back, restore the derived-only
   check first. Keep the writer and its state until outstanding leases end;
   do not hand the same name to a different writer during the transition.

`bezhook 3000 --sub myapp` uses the caller's reader key and limits. It does
not register on the fleet gateways. A normalized name has one active run,
including across reconnects; a repeated registration by the same run does
not extend its lifetime. Only the matching identity and run can close it.
The gate rejects a new run until verified close or expiry. The maximum chosen
lease is 72 hours; an old close cannot revoke a replacement.

## Сквозной TLS для общего входа

Используется прежний wildcard \`*.t.became.bezrabotnyi.com\`, без новой зоны
и нового сервиса DNS. До включения убедитесь, что префикс \`tls-\` не занят
старыми именами или фиксированными маршрутами; не переключайте живые чужие
имена. Разверните обновлённый reader gate и собранный через
\`build_reader_frps.py\` relay с \`vhostHTTPSPort = 26473\`. Gate допускает на
этих именах только \`type=https\` и проверяет владельца, запуск и срок аренды
на каждом новом соединении. Остальные reader-имена остаются HTTP vhost.
Все шлюзы сохраняют одного писателя аренды; для публикации используйте
один маршрут управления и соответствующий ему SNI-вход. Не направляйте
данный SNI на другой независимый frps по ошибке upstream.

Перед HTTPS-сервером nginx поставьте L4-маршрутизацию SNI (или эквивалент
в имеющемся TCP-входе). Пример для локального reader frps:

\`\`\`nginx
stream {
    map $ssl_preread_server_name $bezhook_ingress {
        ~*^tls-[a-z0-9-]+[.]t[.]became[.]bezrabotnyi[.]com$ 127.0.0.1:26473;
        default 127.0.0.1:4443; # прежний TLS-терминатор, включая WSS /~!frp
    }
    server {
        listen 443;
        ssl_preread on;
        proxy_pass $bezhook_ingress;
    }
}
\`\`\`

Сохраните ограничения входа и поддержку имеющихся IPv4/IPv6 адресов.
На прежнем HTTPS-входе и на публичном HTTP-входе для этой зоны отклоняйте
\`tls-*\` в \`Host\` до любого проксирования/редиректа; иначе запрос с SNI одного
имени и Host другого мог бы попасть в HTTP-ветку. Добавьте, например,
\`if ($host ~* "^tls-[a-z0-9-]+[.]t[.]became[.]bezrabotnyi[.]com$") { return 404; }\`
в каждый обслуживающий эту зону HTTP-контекст \`server\` (включая перенесённый
на 4443). Не включайте HTTP upstream или fallback для TLS-имён. Если TLS
upstream выключен, соединение должно закрыться, а не попасть на 4443.
WSS по-прежнему завершается на прежнем HTTPS-сервере: это канал управления,
не TLS посетителя приложения.

На своём stock frps включите \`subDomainHost\` (ваша существующая зона),
\`vhostHTTPSPort\` и токен. Используйте тот же SNI-маршрут для своего имени
или выставьте \`vhostHTTPSPort\` напрямую. Не выставляйте HTTP vhost для
публикуемого имени; если данный frps только для TLS, совсем не настраивайте
\`vhostHTTPPort\`. Ограничьте доступ к управляющему порту и выдавайте токен
только доверенным издателям. Stock frps отказывает в повторной регистрации
живого маршрута, но не хранит резерв имени после отключения клиента.

## Updating an existing Reader installation

An update requires the client-facing URL to work. If the relay is already
unreachable, the public OpenAPI check stops the update before services stop.
If the route fails during the switch or returns the wrong OAuth issuer, the
updater restores the previous local runtime. A rollback cannot repair the
relay. This can delay updates, including security fixes: restore the route,
check `gptadmin tunnel logs`, then retry the update and verify the installed
version. Do not treat local health alone as a successful public update.

## Existing installations

`tunnel enable` can assign an automatic Reader address to a local-only
installation. If you already use a custom public HTTPS address and have no
FRP profile, it stops without changing the OAuth issuer or publishing a second
route. Keep your existing HTTPS route, or explicitly configure your own FRP
profile before enabling it. Do not clear a working issuer to enable Reader.
When switching a managed local server with FRP off, a failed public check
stops the new tunnel and restores the previous server settings and issuer.
The installation keeps its Reader key so a retry uses the same address.

During `gptadmin update` or `gptadmin auto-update run`, `tunnel disable`
waits for the update or rollback to finish. This does not cover the separate
primary-node manager (`gptadmin node update`).
If the installation was removed while waiting, check the current installation
before retrying. On Linux and macOS, `update --auto` also waits for the current change
and rechecks the installation before proceeding. On Linux, removing the
timer during this wait cancels the pending job. A later manual request from
the server still works without a timer if automatic updates remain enabled
in the configuration. Enabling the schedule does
not confirm an update was installed. Other changes, including token rotation,
report that the installation is busy; retry after the update finishes.

## Verification

On Linux with bubblewrap, `go test ./internal/bezhook -run
'^TestFreshNamedReaderHTTPSLease$' -count=1 -v` builds the real CLI and pinned
relay, then runs the clients and two gateways in a loopback-only namespace
with verified TLS. It includes a delayed close and a frozen publisher. No
public reader account or gateway is involved.

Run isolated tests with the reader build and a stock client (no production ports):

```sh
export QA_READER_GATE="$PWD/reader-gate" QA_FRPS="$PWD/reader-frps" QA_FRPC=/path/to/frpc
QA_READER_ON_DEMAND=1 READER_TEST_FRPS="$QA_FRPS" READER_TEST_FRPC="$QA_FRPC" \
  go test -count=1 -v ./internal/readergate ./internal/bezhook
# From the repository root on Linux with nginx on PATH. Require a pass, not a skip:
cd ..
python3 -m pytest tests/test_reader_ingress.py
```
