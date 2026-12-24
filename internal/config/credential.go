package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/secret"
)

const maxKeyBytes = 8 << 10

var variable = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)

func environment(v value) string {
	if !variable.MatchString(v.text) {
		return "must be the name of an environment variable, in capitals, and never the key"
	}
	return ""
}

func (s *Source) locateKey(k map[string]value, base secret.Name) error {
	file, inFile := k["credential_file"]
	env, inEnv := k["credential_env"]
	if inFile && inEnv {
		return &KeyError{Line: max(file.line, env.line), Entry: "credential_env", Reason: "give it or credential_file, not both"}
	}
	s.CredentialEnv = env.text
	if !inFile {
		return nil
	}
	text := file.text
	if rest, found := strings.CutPrefix(text, "~/"); found {
		home, err := os.UserHomeDir()
		if err != nil {
			return &KeyError{Line: file.line, Entry: "credential_file", Reason: err.Error()}
		}
		text = filepath.Join(home, rest)
	}
	s.CredentialFile = resolve(text, base)
	return nil
}

// HasKey reports whether the configuration says where the key of the source
// is.
func (s Source) HasKey() bool {
	return s.CredentialFile != (secret.Name{}) || s.CredentialEnv != ""
}

// Key reads the key of the source from where the configuration says it is. An
// error shows neither what was read nor what the configuration says, where the
// key may have been written by mistake.
func (s Source) Key(getenv func(string) string) (secret.Secret, error) {
	origin, text := "credential_env", getenv(s.CredentialEnv)
	if s.CredentialEnv == "" {
		data, err := fsaccess.ReadPrivate(s.CredentialFile.Raw, maxKeyBytes)
		if err != nil {
			return secret.Secret{}, fmt.Errorf("credential_file: %w", err)
		}
		origin, text = "credential_file", string(data)
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return secret.Secret{}, fmt.Errorf("%s: there is no key in it", origin)
	}
	if strings.ContainsFunc(text, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return secret.Secret{}, fmt.Errorf("%s: it must hold the key alone, in one line", origin)
	}
	return secret.NewSecret(text), nil
}
