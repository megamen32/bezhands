package server

import (
	"os"
	"path/filepath"
	"syscall"
)

func protectedMacHelper() bool {
	for path := approvalHelper; ; path = filepath.Dir(path) {
		m, err := os.Lstat(path)
		if err != nil || m.Mode()&0022 != 0 || m.Sys().(*syscall.Stat_t).Uid != 0 {
			return false
		}
		if path == approvalHelper {
			if !m.Mode().IsRegular() || m.Mode()&0100 == 0 {
				return false
			}
		} else if !m.IsDir() {
			return false
		}
		if path == "/" {
			return true
		}
	}
}
