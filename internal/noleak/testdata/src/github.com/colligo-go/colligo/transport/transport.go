package transport

type Endpoint struct{ raw string }

func (e Endpoint) Reveal() string { return e.raw }

func get(e Endpoint) string { return e.Reveal() }
