package logf

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/secret"
)

func TestLoggerWritesTypedFieldsRedactedOneLinePerCall(t *testing.T) {
	var out bytes.Buffer
	log := NewLogger(&out)
	endpoint, err := secret.NewEndpoint("https://user:" + redactionCanary + "@example.org/api/filereport?token=" + redactionCanary)
	if err != nil {
		t.Fatal(err)
	}
	restricted := planted[secret.Name](t, map[string]any{"raw": "/data/" + redactionCanary, "opaque": "file-1", "restricted": true})
	credential := planted[secret.Secret](t, map[string]any{"v": redactionCanary})
	log.Debug("metadata request",
		Endpoint("url", endpoint),
		Name("file", restricted),
		Secret("token", credential),
		Int("attempt", 2),
		Duration("elapsed", 1500*time.Millisecond),
		Err(errors.New("parse failed")))
	log.Warn("second")
	text := out.String()
	if strings.Contains(text, redactionCanary) {
		t.Fatalf("the log leaks:\n%s", text)
	}
	for _, want := range []string{
		"level=DEBUG", `msg="metadata request"`, "url=https://example.org/api/filereport", "file=file-1",
		"token=[REDACTED]", "attempt=2", "elapsed=1.5s", `error="parse failed"`, "level=WARN",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("lacks %q:\n%s", want, text)
		}
	}
	if strings.Count(text, "\n") != 2 {
		t.Errorf("two calls, %d lines:\n%s", strings.Count(text, "\n"), text)
	}
}

func TestANilLoggerWritesNothing(t *testing.T) {
	var log *Logger
	log.Debug("nothing", Str("k", "v"))
	log.Info("nothing")
	log.Warn("nothing")
	log.Error("nothing")
}
