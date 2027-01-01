package bitwarden

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

// A new login in a shared folder. Bitwarden calls such a folder a collection.

// AgentsFolder is the folder to use when the account can write to several.
const AgentsFolder = "Для агентов"

var (
	errNoFolder    = errors.New("bitwarden: the account has no shared folder it may write to")
	errManyFolders = errors.New("bitwarden: several shared folders and none is named " + AgentsFolder)
	errNewLogin    = errors.New("bitwarden: a new login needs a name, a username and a password")
)

// Folder is a shared folder the account may write to.
type Folder struct {
	ID             string
	OrganizationID string
	Name           string
}

type collectionDoc struct {
	ID             string `json:"id"`
	OrganizationID string `json:"organizationId"`
	Name           string `json:"name"`
	ReadOnly       bool   `json:"readOnly"`
}

// openFolders lists the folders the account may write to. One with a name that
// cannot be read is listed without it.
func openFolders(docs []collectionDoc, orgKeys map[string]Key) []Folder {
	out := []Folder{}
	for _, d := range docs {
		key, ok := orgKeys[d.OrganizationID]
		if !ok || d.ReadOnly || d.ID == "" {
			continue
		}
		name, _ := decryptOptional(key, d.Name)
		out = append(out, Folder{ID: d.ID, OrganizationID: d.OrganizationID, Name: name})
	}
	return out
}

// isAgentsFolder reads a folder name as a person does, ignoring case and outer spaces.
func isAgentsFolder(name string) bool {
	return strings.EqualFold(strings.TrimSpace(name), AgentsFolder)
}

// TargetFolder is where new logins go: the only folder, or the agents' one.
func TargetFolder(folders []Folder) (Folder, error) {
	switch len(folders) {
	case 0:
		return Folder{}, errNoFolder
	case 1:
		return folders[0], nil
	}
	for _, f := range folders {
		if isAgentsFolder(f.Name) {
			return f, nil
		}
	}
	return Folder{}, errManyFolders
}

// NewLogin is the plain text of a login to create.
type NewLogin struct {
	Name, Username, Password string
	Hosts                    []string
}

// uriChecksum is what the official apps compare an address with. They hide an
// address without it, and then do not offer the login on its site.
func uriChecksum(uri string) string {
	sum := sha256.Sum256([]byte(uri))
	return base64.StdEncoding.EncodeToString(sum[:])
}

// NewLoginBody encrypts the login with the key of the folder's organisation
// and returns the body that CreateCipher sends.
func (v Vault) NewLoginBody(folder Folder, l NewLogin, rand io.Reader) ([]byte, error) {
	key, ok := v.orgKeys[folder.OrganizationID]
	if !ok {
		return nil, errNoOrgKey
	}
	if l.Name == "" || l.Username == "" || l.Password == "" {
		return nil, errNewLogin
	}
	var failed error
	enc := func(plain string) string {
		text, err := Encrypt(key, []byte(plain), rand)
		if err != nil && failed == nil {
			failed = err
		}
		return text
	}
	uris := []map[string]any{}
	for _, host := range l.Hosts {
		uri := "https://" + host
		uris = append(uris, map[string]any{"uri": enc(uri), "uriChecksum": enc(uriChecksum(uri)), "match": nil})
	}
	body := map[string]any{
		"collectionIds": []string{folder.ID},
		"cipher": map[string]any{
			"type": itemTypeLogin, "organizationId": folder.OrganizationID, "folderId": nil, "favorite": false, "reprompt": 0,
			"name": enc(l.Name), "notes": nil, "key": nil, "fields": nil, "passwordHistory": nil,
			"login": map[string]any{"username": enc(l.Username), "password": enc(l.Password), "totp": nil, "uris": uris},
		},
	}
	if failed != nil {
		return nil, failed
	}
	return json.Marshal(body)
}

// CreateCipher adds an item to a shared folder and returns its id.
func (c Client) CreateCipher(ctx context.Context, tok Token, body []byte) (string, error) {
	answer, err := c.do(ctx, "create cipher", http.MethodPost, c.APIURL+"/ciphers/create", strings.NewReader(string(body)), jsonContentType, tok)
	if err != nil {
		return "", err
	}
	var made struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(answer, &made); err != nil || made.ID == "" {
		return "", errCipherFormat
	}
	return made.ID, nil
}
