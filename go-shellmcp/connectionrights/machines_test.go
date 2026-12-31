package connectionrights

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"testing"
)

func machineKey(seed byte) (string, string) {
	secret := make([]byte, ed25519.SeedSize)
	secret[0] = seed
	public := ed25519.NewKeyFromSeed(secret).Public().(ed25519.PublicKey)
	sum := sha256.Sum256(public)
	return base64.RawURLEncoding.EncodeToString(public), "SHA256:" + base64.RawURLEncoding.EncodeToString(sum[:])
}

func TestApprovedMachinesAreSignedByHome(t *testing.T) {
	home, _ := SigningKey("home-secret")
	other, _ := SigningKey("other-secret")
	keyA, printA := machineKey(1)
	keyB, printB := machineKey(2)
	list, err := SignMachines(home, []Machine{
		{Name: "outside-b", ServerID: "id-b", PublicKey: keyB, Fingerprint: printB},
		{Name: "outside-a", ServerID: "id-a", PublicKey: keyA, Fingerprint: printA},
	})
	if err != nil {
		t.Fatal(err)
	}
	if list.Machines[0].Name != "outside-a" {
		t.Fatalf("machines are not sorted: %v", list.Machines)
	}
	public := home.Public().(ed25519.PublicKey)
	if err := VerifyMachines(public, list); err != nil {
		t.Fatal("home's own list is refused:", err)
	}
	// The list travels as JSON and stays valid.
	raw, _ := json.Marshal(list)
	var copied MachineList
	if json.Unmarshal(raw, &copied) != nil || VerifyMachines(public, copied) != nil {
		t.Fatalf("the list does not survive JSON: %s", raw)
	}
	if VerifyMachines(other.Public().(ed25519.PublicKey), list) == nil {
		t.Fatal("a list is accepted under another key")
	}
	forged := copied
	forged.Machines = append([]Machine(nil), copied.Machines...)
	forged.Machines[0].Fingerprint = printB
	if VerifyMachines(public, forged) == nil {
		t.Fatal("a changed fingerprint keeps the signature")
	}
	added := copied
	added.Machines = append(append([]Machine(nil), copied.Machines...), Machine{Name: "intruder", ServerID: "x", PublicKey: keyB, Fingerprint: printB})
	if VerifyMachines(public, added) == nil {
		t.Fatal("an added machine keeps the signature")
	}
}

func TestApprovedMachineMatchesOnlyItsOwnKey(t *testing.T) {
	home, _ := SigningKey("home-secret")
	keyA, printA := machineKey(1)
	keyB, printB := machineKey(2)
	list, err := SignMachines(home, []Machine{{Name: "outside-a", ServerID: "id-a", PublicKey: keyA, Fingerprint: printA}})
	if err != nil {
		t.Fatal(err)
	}
	if !list.Approves("outside-a", "id-a", keyA, printA) {
		t.Fatal("the approved machine with its own key is refused")
	}
	for label, c := range map[string][4]string{
		"another name":                 {"outside-x", "id-a", keyA, printA},
		"the name with no key":         {"outside-a", "", "", ""},
		"the name with a new key":      {"outside-a", "id-a", keyB, printB},
		"a fingerprint of another key": {"outside-a", "id-a", keyA, printB},
		"another device id":            {"outside-a", "id-b", keyA, printA},
	} {
		if list.Approves(c[0], c[1], c[2], c[3]) {
			t.Errorf("%s is approved", label)
		}
	}
	if _, err := SignMachines(home, []Machine{{Name: "bad", ServerID: "id", PublicKey: keyA, Fingerprint: printB}}); err == nil {
		t.Fatal("home signs a fingerprint that is not of the key")
	}
	if _, err := SignMachines(home, []Machine{{Name: "a", ServerID: "1", PublicKey: keyA, Fingerprint: printA}, {Name: "a", ServerID: "2", PublicKey: keyB, Fingerprint: printB}}); err == nil {
		t.Fatal("home signs one name twice")
	}
}
