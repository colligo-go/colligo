//go:build !linux

package fsaccess

func renameNoReplace(from, to string) error { return renameIfAbsent(from, to) }
