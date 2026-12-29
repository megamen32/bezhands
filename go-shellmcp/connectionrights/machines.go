package connectionrights

import (
	"cmp"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
)

// A standby node never approves a machine itself: the owner approves at home.
// Home signs the list of approved machines with the key of its decisions, and
// each entry pins the machine's own device key. A name alone is no proof: every
// executor holding the shared shell token could claim any name.
//
// The signature covers machinesLabel followed by the JSON of the sorted
// entries, exactly as MachineList.Machines is marshalled.

const machinesLabel = "bezhands/approved-machines/v1\n"

// Machine is one approved executor: its queue name and its device key, as the
// executor reports them in every poll (server_id, public_key, fingerprint).
type Machine struct {
	ShellTokenHash string `json:"shell_token_hash,omitempty"`
	Name           string `json:"name"`
	ServerID       string `json:"server_id"`
	PublicKey      string `json:"public_key"`
	Fingerprint    string `json:"fingerprint"`
}

// MachineList is the signed list home hands to a standby.
type MachineList struct {
	Machines  []Machine `json:"machines"`
	Signature string    `json:"signature"`
}

var errMachines = errors.New("invalid signed list of approved machines")

// Fingerprint is the fingerprint an executor reports for its device key.
func Fingerprint(publicKey string) string {
	raw, err := base64.RawURLEncoding.DecodeString(publicKey)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return ""
	}
	sum := sha256.Sum256(raw)
	return "SHA256:" + base64.RawURLEncoding.EncodeToString(sum[:])
}

func (m Machine) valid() bool {
	return m.Name != "" && m.ServerID != "" && m.Fingerprint != "" && Fingerprint(m.PublicKey) == m.Fingerprint
}

func machinesBytes(machines []Machine) ([]byte, error) {
	raw, err := json.Marshal(machines)
	return append([]byte(machinesLabel), raw...), err
}

func checkMachines(machines []Machine) error {
	for i, m := range machines {
		if !m.valid() || i > 0 && machines[i-1].Name >= m.Name {
			return errMachines
		}
	}
	return nil
}

// SignMachines signs the approved machines, sorted by name. Every entry needs a
// device key whose fingerprint matches; one name appears at most once.
func SignMachines(key ed25519.PrivateKey, machines []Machine) (MachineList, error) {
	sorted := slices.SortedFunc(slices.Values(machines), func(a, b Machine) int { return cmp.Compare(a.Name, b.Name) })
	if len(key) != ed25519.PrivateKeySize || checkMachines(sorted) != nil {
		return MachineList{}, errMachines
	}
	message, err := machinesBytes(sorted)
	if err != nil {
		return MachineList{}, err
	}
	return MachineList{Machines: sorted, Signature: base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, message))}, nil
}

// VerifyMachines accepts a list home signed with key, and nothing else.
func VerifyMachines(key ed25519.PublicKey, list MachineList) error {
	signature, err := base64.RawURLEncoding.Strict().DecodeString(list.Signature)
	if err != nil || len(signature) != ed25519.SignatureSize || len(key) != ed25519.PublicKeySize || checkMachines(list.Machines) != nil {
		return errMachines
	}
	message, err := machinesBytes(list.Machines)
	if err != nil || !ed25519.Verify(key, message, signature) {
		return errMachines
	}
	return nil
}

// Approves says whether the executor named name, reporting this device key,
// is a machine home approved. The caller verified the list.
func (list MachineList) Approves(name, serverID, publicKey, fingerprint string) bool {
	i, found := slices.BinarySearchFunc(list.Machines, name, func(m Machine, name string) int { return cmp.Compare(m.Name, name) })
	if !found {
		return false
	}
	m := list.Machines[i]
	return m.ServerID == serverID && m.PublicKey == publicKey && m.Fingerprint == fingerprint && Fingerprint(publicKey) == fingerprint
}
