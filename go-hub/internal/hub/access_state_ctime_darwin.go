package hub

import (
	"os"
	"syscall"
	"time"
)

// accessFileChangeTime is when the system last recorded a change of the file.
// Zero means that it is not known, and the file is then read every time.
func accessFileChangeTime(info os.FileInfo) time.Time {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return time.Time{}
	}
	return time.Unix(int64(stat.Ctimespec.Sec), int64(stat.Ctimespec.Nsec))
}
