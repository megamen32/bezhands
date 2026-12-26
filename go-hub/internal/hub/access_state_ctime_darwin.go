package hub

import (
	"os"
	"syscall"
	"time"
)

// accessFileChangeTime is when the system last recorded a change of the file.
func accessFileChangeTime(info os.FileInfo) time.Time {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return info.ModTime()
	}
	return time.Unix(int64(stat.Ctimespec.Sec), int64(stat.Ctimespec.Nsec))
}
