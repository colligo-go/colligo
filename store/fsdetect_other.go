//go:build !linux

package store

func detectFilesystem(string) (Filesystem, error) {
	return Filesystem{Type: "unknown"}, nil
}
