package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/megamen32/gptadmin/go-shellmcp/machineid"
)

func TestPollLearnsNetworkForHeartbeat(t *testing.T) {
	if machineid.ID("one") == "" {
		t.Skip("no OS machine observation")
	}
	for _, network := range []string{"one", "two", ""} {
		var got Beat
		h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
					t.Error(err)
				}
			} else if r.URL.Query().Has("physical_machine_id") {
				t.Error("unexpected ID on first poll")
			}
			w.Header().Set(machineid.NetworkHeader, network)
			w.Write([]byte(`{}`))
		}))
		c := New(h.URL, nil, "", "", "")
		beat := Beat{Name: "client"}
		if _, _, err := c.PollQueue(context.Background(), beat, 1); err != nil {
			t.Fatal(err)
		}
		_, _, err := c.Heartbeat(context.Background(), beat)
		h.Close()
		if err != nil || got.PhysicalMachineID != machineid.ID(network) {
			t.Fatal("client and node disagree", err)
		}
	}
}

func TestNewBeatAnnouncesHostIdentity(t *testing.T) {
	beat := NewBeat(nil, "http://127.0.0.1:1", "long_poll", 1083)
	if beat.PhysicalMachineID != "" {
		t.Fatal("announced physical machine before learning the network")
	}
	if strings.TrimSpace(beat.Hostname) == "" {
		t.Fatal("beat without hostname")
	}
	if strings.TrimSpace(beat.Arch) == "" {
		t.Fatal("beat without arch")
	}
	if strings.TrimSpace(beat.OS) == "" {
		t.Fatal("beat without os")
	}
	raw, err := json.Marshal(beat)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"hostname"`, `"arch"`, `"os"`, `"cores"`, `"mem_mb"`, `"build_version"`} {
		if !strings.Contains(string(raw), key) {
			t.Fatalf("heartbeat omitted %s: %s", key, raw)
		}
	}
}

func TestPollQueueAnnouncesHostIdentity(t *testing.T) {
	query := make(chan string, 1)
	hubServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case query <- r.URL.RawQuery:
		default:
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{}`))
	}))
	defer hubServer.Close()

	client := New(hubServer.URL, nil, "token", "", "")
	beat := NewBeat(nil, hubServer.URL, "long_poll", 1083)
	// Memory discovery can be unavailable; preserve the heartbeat's explicit zero.
	beat.MemMB = 0
	if _, _, err := client.PollQueue(context.Background(), beat, 0); err != nil {
		t.Fatal(err)
	}
	raw := <-query
	if !strings.Contains(raw, "mem_mb=0") {
		t.Fatalf("queue poll omitted unknown memory value: %s", raw)
	}
	for _, key := range []string{"hostname=", "arch=", "os=", "cores=", "mem_mb=", "build_version="} {
		if !strings.Contains(raw, key) {
			t.Fatalf("queue poll omitted %s: %s", key, raw)
		}
	}
}
