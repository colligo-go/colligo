package fsaccess

type FSAccess struct{}

func Open(read func(FSAccess) string) {}

func Reveal(read func(FSAccess) string) string { return read(FSAccess{}) }

func Rel(dir, target func(FSAccess) string) (string, error) { return read(dir) + read(target), nil }

func Exists(read func(FSAccess) string) bool { return read(FSAccess{}) != "" }

type Key struct{ path string }

func KeyOf(read func(FSAccess) string) Key { return Key{read(FSAccess{})} }

func (Key) String() string { return "path key" }

func read(accessor func(FSAccess) string) string { return accessor(FSAccess{}) }
