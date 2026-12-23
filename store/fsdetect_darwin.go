package store

import "syscall"

func detectFilesystem(dir string) (Filesystem, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(dir, &stat); err != nil {
		return Filesystem{}, err
	}
	kind := make([]byte, 0, len(stat.Fstypename))
	for _, c := range stat.Fstypename {
		if c == 0 {
			break
		}
		kind = append(kind, byte(c))
	}
	return classifyDarwin(string(kind)), nil
}
