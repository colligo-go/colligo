//go:build !linux

package store

import "os"

func inodeOf(os.FileInfo) int64 { return 0 }
