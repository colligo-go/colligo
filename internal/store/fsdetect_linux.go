package store

import "syscall"

func detectFilesystem(dir string) (Filesystem, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(dir, &stat); err != nil {
		return Filesystem{}, err
	}
	return classifyLinux(uint32(stat.Type)), nil
}
