package secret

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/printable"
)

// Name wraps a file name or path. Classification travels inside the value:
// only code that knows it can construct a restricted Name.
type Name struct {
	raw        string
	opaque     string
	restricted bool
}

// NewName makes a public name, which prints as it is.
func NewName(raw string) Name { return Name{raw: raw} }

// RestrictedName makes a name that prints opaque wherever raw would show.
func RestrictedName(raw, opaque string) Name {
	return Name{raw: raw, opaque: opaque, restricted: true}
}

// Restrict returns n as a restricted name that prints opaque.
func (n Name) Restrict(opaque string) Name { return RestrictedName(n.raw, opaque) }

// String is the path of a public name, and the opaque text of a restricted one.
func (n Name) String() string {
	if n.restricted {
		return n.opaque
	}
	return n.raw
}

// Restricted reports whether n prints an opaque text in place of its path, and
// so whether a file created with it is for its owner alone.
func (n Name) Restricted() bool { return n.restricted }

// Format writes the name for a person to read: a name that would move the
// cursor or start another line is shown with escapes. String stays exact.
func (n Name) Format(f fmt.State, verb rune) {
	fmt.Fprintf(f, fmt.FormatString(f, verb), printable.Text(n.String()))
}

func (n Name) GoString() string             { return n.String() }
func (n Name) MarshalJSON() ([]byte, error) { return json.Marshal(n.String()) }

// Raw returns the real path, public or restricted. It needs an
// fsaccess.FSAccess, which only internal/fsaccess can make, and the noleak
// analyzer reports any use elsewhere.
func (n Name) Raw(fs fsaccess.FSAccess) string {
	_ = fs
	return n.raw
}

func (n Name) made(raw, mark string) Name {
	out := Name{raw: raw, restricted: n.restricted}
	if n.restricted {
		out.opaque = n.opaque + mark
	}
	return out
}

// WithSuffix names the file next to n whose name adds suffix, such as the
// .part of a download. As in every name made from n, its classification stays.
func (n Name) WithSuffix(suffix string) Name { return n.made(n.raw+suffix, suffix) }

// WithoutSuffix names the file next to n whose name lacks suffix.
func (n Name) WithoutSuffix(suffix string) Name {
	return n.made(strings.TrimSuffix(n.raw, suffix), "")
}

// Dir names the folder that holds n.
func (n Name) Dir() Name { return n.made(filepath.Dir(n.raw), "/..") }

// Base names the last element of n, without its folder.
func (n Name) Base() Name { return n.made(filepath.Base(n.raw), "") }

// Join names rel inside the folder n. It is restricted when either is, and a
// restricted folder hides a rel that is not.
func (n Name) Join(rel Name) Name {
	raw := filepath.Join(n.raw, rel.raw)
	if rel.restricted {
		return rel.made(raw, "")
	}
	return n.made(raw, "/[REDACTED]")
}

// Absolute names the same file by its absolute path.
func (n Name) Absolute() (Name, error) {
	abs, err := fsaccess.Absolute(n.Raw)
	return n.made(abs, ""), err
}

// RealPath names the file that n leads to once symbolic links are followed. For
// one that does not exist it is the name that creating n would give it.
func (n Name) RealPath() (Name, error) {
	file, err := fsaccess.RealPath(n.Raw)
	return n.made(file, ""), err
}

// Rel names n relative to the folder dir, with / between its parts, as a lock
// writes it. A file outside dir is an error.
func (n Name) Rel(dir Name) (Name, error) {
	rel, err := fsaccess.Rel(dir.Raw, n.Raw)
	return n.made(rel, ""), err
}
