package secret

// Secret never exposes its value through printing or serialization. The value
// is behind a pointer, which fmt does not follow inside another value.
type Secret struct{ v *string }

func NewSecret(value string) Secret { return Secret{v: &value} }

func (Secret) String() string               { return "[REDACTED]" }
func (Secret) GoString() string             { return "[REDACTED]" }
func (Secret) MarshalJSON() ([]byte, error) { return []byte(`"[REDACTED]"`), nil }

// Reveal returns the value. Only transport/ may call it; the noleak analyzer
// fails the build anywhere else.
func (s Secret) Reveal() string {
	if s.v == nil {
		return ""
	}
	return *s.v
}
