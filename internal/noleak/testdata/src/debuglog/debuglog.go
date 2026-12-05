package debuglog

type Endpoint struct{ raw string }

func (e Endpoint) Reveal() string { return e.raw }
func (e Endpoint) String() string { return "redacted" }

type Field struct {
	label string
	value any
}

func Str(label, value string) Field { return Field{label: label, value: value} }

func Debug(msg string, fields ...Field) {}

func logRequest(e Endpoint, status int) {
	Debug("metadata request", Str("url", e.String()))
	Debug("metadata request", Str("url", e.Reveal())) // want `call to e\.Reveal outside internal/fsaccess or transport/`
}

func logResponse(responseURL string, size int64) { // want `field/parameter "responseURL" is a raw string where the domain requires secret\.Name, secret\.Endpoint or secret\.Secret`
	Debug("metadata response", Str("url", responseURL))
}

type bodyRecord struct {
	ContentType string
	BodyHash    string
	BodyFile    string // want `field/parameter "BodyFile" is a raw string where the domain requires secret\.Name, secret\.Endpoint or secret\.Secret`
}
