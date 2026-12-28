package machinehint

import (
	"strings"
	"testing"
)

func TestMachineFingerprint(t *testing.T) {
	system := physicalIDFromObservation("darwin", `"IOPlatformUUID" = "91721A55-253F-4F62-A754-6B3327A83347"`)
	user := physicalIDFromObservation("darwin", `"IOPlatformUUID" = "91721a55-253f-4f62-a754-6b3327a83347"`)
	clone := physicalIDFromObservation("darwin", `"IOPlatformUUID" = "81721a55-253f-4f62-a754-6b3327a83347"`)
	const origin = "https://hub.example"
	id := Fingerprint(origin, system)
	if !Valid(id) || id != Fingerprint("https://HUB.example:443/", user) || id == Fingerprint(origin, clone) || id == Fingerprint("https://other.example", system) || Fingerprint(origin, "") != "" {
		t.Fatal("machine or network scope")
	}
}

func TestPhysicalIDFromObservation(t *testing.T) {
	const uuid = "91721A55-253F-4F62-A754-6B3327A83347"
	const a = "91721a55253f4f62a7546b3327a83347"
	const b = "81721a55253f4f62a7546b3327a83347"
	for _, tc := range []struct {
		platform, left, right string
		equivalent            bool
	}{
		{"linux", a + "\n", strings.ToUpper(a), true},
		{"linux", a, b, false},
		{"darwin", ` "IOPlatformUUID" = "` + uuid + `"`, "", false},
		{"windows", "    MachineGuid    REG_SZ    " + uuid + "\r\n", "", false},
	} {
		left, right := physicalIDFromObservation(tc.platform, tc.left), physicalIDFromObservation(tc.platform, tc.right)
		if !strings.HasPrefix(left, "p") || len(left) != 65 || (left == right) != tc.equivalent || strings.Contains(left, a) {
			t.Errorf("wrong observation behavior for %s", tc.platform)
		}
	}
	for _, raw := range []string{"localhost", "", strings.Repeat("0", 32), strings.Repeat("x", 32)} {
		if id := physicalIDFromObservation("linux", raw); id != "" {
			t.Error("accepted unavailable or malformed identity")
		}
	}
}
