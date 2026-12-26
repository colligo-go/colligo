package fsaccess

import (
	"os"
	"path/filepath"
	"strings"
)

var syncedFolders = []string{"dropbox", "google drive", "googledrive", "my drive", "onedrive", "icloud drive", "icloud~", "com~apple~clouddocs", "mobile documents", "cloudstorage", "sync", "nextcloud"}

// OthersMayUse reports whether the mode of the file or folder at name lets
// anyone but its owner read, write or enter it.
func OthersMayUse(name Path) (bool, error) {
	info, err := os.Stat(Reveal(name))
	if err != nil {
		return false, sanitize(err)
	}
	return info.Mode().Perm()&0o077 != 0, nil
}

// Synced reports whether name is inside a folder that a program copies to a
// cloud: one with the name that a known program gives it, or one of others.
func Synced(name Path, others []Name) bool {
	path := KeyOf(name).path
	for _, folder := range strings.Split(filepath.ToSlash(strings.ToLower(path)), "/") {
		for _, known := range syncedFolders {
			if rest, ok := strings.CutPrefix(folder, known); ok && (rest == "" || strings.HasSuffix(known, "~") || strings.ContainsAny(rest[:1], " -(")) {
				return true
			}
		}
	}
	for _, other := range others {
		if _, err := Rel(func(FSAccess) string { return KeyOf(other.Raw).path }, func(FSAccess) string { return path }); err == nil {
			return true
		}
	}
	return false
}
