//go:build !linux && !darwin

package node

// A Full is installed on Linux and macOS only.
func nativeUpdateJob() (updateJob, bool) { return updateJob{}, false }
