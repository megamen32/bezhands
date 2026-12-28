package hub

import (
	"net/url"
	"strings"
)

// connectionName is how the owner recognizes a connection. The connection list,
// the call journal and the audit read it from here, so all three show one name.
type connectionName struct {
	Name string `json:"name"`
	App  string `json:"app"`
	Site string `json:"site,omitempty"`
	// Named tells a name the owner chose from the default one.
	Named bool `json:"named"`
}

// A known site outranks client_name, because registration is open and anyone
// may call itself Claude.
var connectionApps = map[string]string{
	"claude.ai": "Claude", "claude.com": "Claude",
	"chatgpt.com": "ChatGPT", "chat.openai.com": "ChatGPT",
}

func connectionSite(redirects []string) string {
	for _, raw := range redirects {
		if u, err := url.Parse(raw); err == nil && u.Hostname() != "" {
			return u.Hostname()
		}
	}
	return ""
}

func connectionApp(site, clientName string) string {
	if app := connectionApps[site]; app != "" {
		return app
	}
	if name := strings.TrimSpace(clientName); name != "" {
		return redactConsoleMessage(name)
	}
	if site != "" && site != "localhost" && site != "127.0.0.1" && site != "::1" {
		return site
	}
	return "Приложение"
}

func connectionSuffix(id string) string { return id[max(0, len(id)-6):] }

// Up to 1278 a connection nobody named was stored as "Подключение ab12cd". That
// text says nothing about the application, so it counts as no name.
func connectionAlias(id, alias string) string {
	if alias = strings.TrimSpace(alias); alias == "Подключение "+connectionSuffix(id) {
		return ""
	}
	return redactConsoleMessage(alias)
}

func nameConnection(id, alias, clientName string, redirects []string) connectionName {
	site := connectionSite(redirects)
	out := connectionName{App: connectionApp(site, clientName), Site: site}
	if out.Name = connectionAlias(id, alias); out.Name != "" {
		out.Named = true
		return out
	}
	out.Name = out.App + " · " + connectionSuffix(id)
	return out
}

func nameOAuthConnection(id string, clients map[string]oauthClientMetadata) connectionName {
	client := clients[id]
	registered := client.ClientName
	if registered == "" {
		registered = clients[client.RegistrationID].ClientName
	}
	return nameConnection(id, client.Alias, registered, client.RedirectURIs)
}

// registrationsOnly finds applications whose every sign-in is a connection of
// its own. The registration behind them has no access and is no connection: in
// a list it would be the same application a second time.
func registrationsOnly(clients map[string]oauthClientMetadata, tokens map[string]managedMCPToken) map[string]bool {
	out := map[string]bool{}
	for _, client := range clients {
		if client.RegistrationID != "" {
			out[client.RegistrationID] = true
		}
	}
	for _, token := range tokens {
		if token.TokenKind == "oauth_refresh" && token.OAuthBindingID == "" {
			delete(out, token.ClientID)
		}
	}
	return out
}

// nameRegistration names an application that only stands behind its sign-ins.
// With one sign-in it is that connection; with several no single one is right.
func nameRegistration(id string, clients map[string]oauthClientMetadata) connectionName {
	only := ""
	for signIn, client := range clients {
		if client.RegistrationID != id {
			continue
		}
		if only != "" {
			name := nameOAuthConnection(id, clients)
			name.Name, name.Named = name.App+", вход", false
			return name
		}
		only = signIn
	}
	return nameOAuthConnection(only, clients)
}

func nameManagedConnection(record managedMCPToken) connectionName {
	name := connectionAlias(record.ID, firstNonEmpty(record.BootstrapLabel, record.ClientID))
	return connectionName{Name: name, App: "Токен", Named: true}
}

// connectionNames resolves ids seen in a journal to the names of today, so a
// rename also reaches older lines. An id that is gone is left out.
func (s *Server) connectionNames(ids map[string]bool) map[string]connectionName {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]connectionName, len(ids))
	registrations := registrationsOnly(s.oauthClients, s.managedMCP)
	for id := range ids {
		if registrations[id] {
			out[id] = nameRegistration(id, s.oauthClients)
			continue
		}
		if _, ok := s.oauthClients[id]; ok {
			out[id] = nameOAuthConnection(id, s.oauthClients)
		} else if record, ok := s.managedMCP[id]; ok {
			out[id] = nameManagedConnection(record)
		}
	}
	return out
}
