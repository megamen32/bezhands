//go:build !linux && !darwin

package hub

import (
	"os"
	"time"
)

// This system reports no separate change time through os.FileInfo.
func accessFileChangeTime(info os.FileInfo) time.Time { return info.ModTime() }
