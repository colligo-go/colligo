package nottransport

type Name struct{ raw string }

func (n Name) Raw() string { return n.raw }

func useRaw(n Name) string {
	return n.Raw() // want `call to n\.Raw outside internal/fsaccess or transport/`
}
