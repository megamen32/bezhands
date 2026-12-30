//go:build linux || darwin

// Package rootservice gives root to a client that has none of its own: a Full
// that has to live in the desktop session of its user.
//
// A tiny service of the system starts for one permitted command and ends with
// it. It believes neither the client nor its user, only a permit that a Hub at
// home signed after the owner's answer: for this machine, one job and a short
// time. It then holds the door of that command open, see sudodoor.
package rootservice

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"
)

// Permit is what the Hub sent with the command.
type Permit struct {
	Job    string `json:"job"`
	Signed string `json:"signed"`
}

type answer struct {
	Dir   string `json:"dir,omitempty"`
	Error string `json:"error,omitempty"`
}

var socketPath = "/var/run/bezhands-root.sock"

// Present reports whether the owner installed the service here.
func Present() bool {
	info, err := os.Stat(socketPath)
	return err == nil && info.Mode()&os.ModeSocket != 0
}

// Door is the open permission of one command.
type Door struct {
	conn net.Conn
	dir  string
}

func Open(permit Permit) (*Door, error) {
	conn, err := net.DialTimeout("unix", socketPath, 10*time.Second)
	if err != nil {
		return nil, fmt.Errorf("the root service of this machine does not answer: %w", err)
	}
	var got answer
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	if err = json.NewEncoder(conn).Encode(permit); err == nil {
		err = json.NewDecoder(conn).Decode(&got)
	}
	if err == nil && got.Error != "" {
		err = errors.New(got.Error)
	}
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("the root service of this machine refused: %w", err)
	}
	_ = conn.SetDeadline(time.Time{})
	return &Door{conn: conn, dir: got.Dir}, nil
}

func (d *Door) Dir() string     { return d.dir }
func (d *Door) Program() string { return filepath.Join(d.dir, "sudo") }

// Close ends the permission. What the command left in the background goes on.
func (d *Door) Close() { _ = d.conn.Close() }

// Stop ends its programs too.
func (d *Door) Stop() { _, _ = d.conn.Write([]byte(stopWord)) }

const stopWord = "stop\n"
