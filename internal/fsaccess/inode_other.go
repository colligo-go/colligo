//go:build !linux

package fsaccess

import "os"

func inodeOf(os.FileInfo) int64 { return 0 }
