//go:build !linux && !darwin

package hub

import (
	"os"
	"time"
)

// This system reports no separate change time through os.FileInfo. Without it an
// edit that keeps the size and the modification time would go unseen, so the
// access files are read every time here.
func accessFileChangeTime(os.FileInfo) time.Time { return time.Time{} }
