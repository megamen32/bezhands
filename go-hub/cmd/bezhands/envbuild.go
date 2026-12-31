package main

import (
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
)

// buildEnv merges the role into the existing env. Existing values (secrets,
// ports, choices) are kept; an update changes nothing but the program files.
func buildEnv(l layout, env map[string]string, o *setupOptions) map[string]string {
	out := map[string]string{}
	for key, value := range env {
		out[key] = value
	}
	set := func(key, value string) {
		if out[key] == "" {
			out[key] = value
		}
	}
	if o.update {
		out["GPTADMIN_INSTALL_ROLE"] = o.role
		if current := out["SHELLMCP_SERVICE_NAME"]; o.role == "executor" && (current == "" || current == legacyServiceNames[shellmcpUnit]) {
			out["SHELLMCP_SERVICE_NAME"] = shellmcpUnit
		}
		return out
	}
	out["GPTADMIN_INSTALL_MODE"] = l.scope
	out["GPTADMIN_INSTALL_ROLE"] = o.role
	set("GPTADMIN_HOME", l.home)
	set("GPTADMIN_CONFIG_DIR", l.configDir)
	set("GPTADMIN_AUDIT_LOG", filepath.Join(l.logDir, "audit.log"))
	set("GPTADMIN_AUTO_UPDATE", "true")
	set("GPTADMIN_AUTO_UPDATE_INTERVAL_SEC", "21600")
	set("GPTADMIN_SECURITY_MODE", "normal")
	for _, slot := range []string{"BROWSER_USE", "COMPUTER_USE", "SECRETS"} {
		set("GPTADMIN_SLOT_"+slot, "inherit")
	}
	set("GREPMESH_ENABLE", "false")
	set("SHELLMCP_TOKEN", randomHex(16))
	set("SHELLMCP_BIND", "127.0.0.1")
	set("SHELLMCP_PORT", "25900")
	set("SHELLMCP_IDENTITY_DIR", l.configDir)
	out["SHELL_IDENTITY_DIR"] = out["SHELLMCP_IDENTITY_DIR"]
	set("SHELLMCP_MCP_CONFIG", filepath.Join(l.configDir, "mcp-supervisor.json"))
	defaultUser(out)
	if o.role == "node" {
		out["INSTALL_HUB"], out["INSTALL_SHELLMCP"] = "true", "false"
		set("GPTADMIN_MESH_MODE", "ordered")
		set("GPTADMIN_INSTRUCTION_EDITION", "bezhands")
		set("GPTADMIN_PUBLIC_DIR", l.publicDir())
		set("ADMIN_PASSWORD", randomHex(16))
		set("OAUTH_CLIENT_SECRET", randomHex(32))
		set("SHELLMCP_SELF_REPAIR_DISABLE", "1")
		out["HUB_BIND"], out["HUB_PORT"] = "127.0.0.1", o.hubPort
		out["TUNNEL_MODE"], out["FRP_ENABLE"], out["CLOUDFLARE_TUNNEL_ENABLE"] = "none", "false", "false"
		address := "http://127.0.0.1:" + o.hubPort
		delete(out, "HUB_PUBLIC_URL")
		if o.publicURL != "" {
			address = o.publicURL
			out["HUB_PUBLIC_URL"] = o.publicURL
		}
		out["HUB_URL"], out["PUBLIC_ORIGIN"], out["MCP_RESOURCE"] = address, address, address
		return out
	}
	out["INSTALL_HUB"], out["INSTALL_SHELLMCP"] = "false", "true"
	for _, key := range hubAuthKeys {
		delete(out, key)
	}
	out["HUB_URL"], out["PUBLIC_ORIGIN"], out["MCP_RESOURCE"] = o.hubURL, o.hubURL, o.hubURL
	out["QUEUE_URL"] = o.hubURL + "/queue"
	out["SHELLMCP_TRANSPORT"], out["SHELLMCP_QUEUE"], out["SHELLMCP_HEARTBEAT"], out["HB_INTERVAL_S"] = "polling", "1", "1", "30"
	out["SHELLMCP_URL"] = ""
	set("SHELLMCP_AUTO_UPDATE", "1")
	set("SHELLMCP_SELF_REPAIR_DISABLE", "0")
	set("SHELLMCP_LEGACY_MANIFEST_UPDATE", "0")
	set("SHELLMCP_UPDATE_INTERVAL_S", "3600")
	set("SHELLMCP_UPDATE_TOKEN", out["SHELLMCP_TOKEN"])
	out["SHELLMCP_UPDATE_MANIFEST_URL"] = o.hubURL + "/artifacts/shellmcp.json"
	out["SHELLMCP_SERVICE_NAME"], out["SHELLMCP_SERVICE_SCOPE"] = shellmcpUnit, l.scope
	out["FRP_ENABLE"] = "false"
	if l.scope == "system" {
		set("SHELLMCP_FILE_CHECKPOINT_ROOT", "/var/lib/gptadmin/file-checkpoints")
	}
	return out
}

// defaultUser keeps the invoking non-root account for ordinary commands.
func defaultUser(out map[string]string) {
	if out["SHELLMCP_DEFAULT_USER"] != "" {
		return
	}
	name := firstNonEmpty(os.Getenv("SHELLMCP_DEFAULT_USER"), os.Getenv("SHELL_DEFAULT_USER"), os.Getenv("SUDO_USER"))
	if name == "" && os.Geteuid() != 0 {
		if current, err := user.Current(); err == nil {
			name = current.Username
		}
	}
	if name == "" || name == "root" {
		return
	}
	home := ""
	if account, err := user.Lookup(name); err == nil {
		home = account.HomeDir
	}
	if home == "" {
		home = "/home/" + name
	}
	out["SHELLMCP_DEFAULT_USER"], out["SHELLMCP_DEFAULT_HOME"], out["SHELLMCP_DEFAULT_CWD"] = name, home, home
}

// printNextSteps tells the user what was installed and how to go on.
func printNextSteps(l layout, env map[string]string, o *setupOptions, stdout io.Writer) {
	state := l.unitActive(roleUnit(o.role))
	fmt.Fprintf(stdout, "\n✅ BezHands %s установлен: %s (%s)\n  программа: %s  настройки: %s\n", roleName(o.role), state, roleUnit(o.role), l.home, l.configDir)
	if o.role == "node" {
		address := env["HUB_URL"]
		if o.publicURL != "" {
			fmt.Fprintf(stdout, "  Server: %s — ваш адрес; локально http://127.0.0.1:%s\n", address, env["HUB_PORT"])
		} else {
			fmt.Fprintf(stdout, "  Server: %s — доступен только с этой машины (без выхода в Интернет)\n", address)
		}
		fmt.Fprintln(stdout, "  Пароль администратора и секреты: bezhands tokens (файл настроек доступен только владельцу)")
		if o.join {
			fmt.Fprintln(stdout, "  Подключение к существующей сети: Server установлен отдельно. Владелец сети должен разрешить это устройство на своём Server (имя и отпечаток: bezhands status), затем повторите: bezhands setup --join")
		}
	} else {
		fmt.Fprintf(stdout, "  Server: %s\n", env["HUB_URL"])
		if o.installLink != "" {
			fmt.Fprintln(stdout, "  Устройство заранее одобрено владельцем Server: подключение установится само.")
		} else {
			fmt.Fprintln(stdout, "  Запрос на подключение отправлен: на Server появится это устройство (имя и отпечаток ниже). Владелец одобряет его — и всё подключено.")
		}
		if identity := readIdentity(l.identityFile(env)); identity.Fingerprint != "" {
			fmt.Fprintf(stdout, "  Это устройство: %s  отпечаток %s\n", identity.Name, identity.Fingerprint)
		}
	}
	if l.scope == "user" {
		l.ensureLinger(stdout)
	}
	fmt.Fprintf(stdout, "\nДальше:\n  bezhands status      # состояние\n  bezhands update      # обновить до следующей версии\n%s", pathHint(l))
}

func pathHint(l layout) string {
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == filepath.Dir(l.cliPath) {
			return ""
		}
	}
	return fmt.Sprintf("  Добавьте команду в PATH: export PATH=\"%s:$PATH\"\n", filepath.Dir(l.cliPath))
}
