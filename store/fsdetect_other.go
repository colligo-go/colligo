//go:build !linux && !darwin

package store

func detectFilesystem(string) (Filesystem, error) {
	return Filesystem{Type: "unknown"}, nil
}
