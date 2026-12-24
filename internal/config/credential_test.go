package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/secret"
)

const canary = "7f3aCANARY9c21"

func TestTheConfigurationSaysWhereTheKeyOfASourceIs(t *testing.T) {
	t.Setenv("HOME", "/home/someone")
	for said, want := range map[string]Source{
		"":                                     {},
		"credential_file = \"keys/ncbi\"":      {CredentialFile: secret.NewName("/studies/liver/keys/ncbi")},
		"credential_file = \"/etc/keys/ncbi\"": {CredentialFile: secret.NewName("/etc/keys/ncbi")},
		"credential_file = \"~/.config/ncbi\"": {CredentialFile: secret.NewName("/home/someone/.config/ncbi")},
		"credential_file = \"~other/ncbi\"":    {CredentialFile: secret.NewName("/studies/liver/~other/ncbi")},
		"credential_env = \"NCBI_API_KEY\"":    {CredentialEnv: "NCBI_API_KEY"},
	} {
		want.Classification = "public"
		got := parse(t, "[sources.geo]\nclassification = \"public\"\n"+said+"\n").Sources["geo"]
		if got != want || got.HasKey() != (said != "") {
			t.Errorf("%s gave %+v, has a key %v", said, got, got.HasKey())
		}
	}
	for name, said := range map[string]string{
		"two origins":         "credential_file = \"a\"\ncredential_env = \"A\"",
		"no file":             "\ncredential_file = \" \"",
		"no variable":         "\ncredential_env = \"\"",
		"the key as variable": "\ncredential_env = \"" + canary + "\"",
		"a command":           "\ncredential_command = \"pass show ncbi\"",
	} {
		_, err := Parse([]byte("[sources.geo]\nclassification = \"public\"\n"+said+"\n"), base)
		var refused *KeyError
		if !errors.As(err, &refused) || refused.Line != 4 || strings.Contains(err.Error(), "CANARY") {
			t.Errorf("%s: %v", name, err)
		}
	}
	t.Setenv("HOME", "")
	if _, err := Parse([]byte("[sources.geo]\nclassification = \"public\"\ncredential_file = \"~/ncbi\"\n"), base); err == nil {
		t.Error("a home that nobody knows gave a file")
	}
}

func TestTheKeyComesFromItsFileOrItsVariable(t *testing.T) {
	file := filepath.Join(t.TempDir(), canary)
	fromFile, fromEnv := Source{CredentialFile: secret.NewName(file)}, Source{CredentialEnv: "NCBI_API_KEY"}
	for name, c := range map[string]struct {
		held string
		says string
	}{
		"the key":                   {canary, ""},
		"the key and a line break":  {canary + "\r\n", ""},
		"nothing":                   {"", "there is no key in it"},
		"a line break alone":        {"\n", "there is no key in it"},
		"two lines":                 {canary + "\n" + canary, "the key alone, in one line"},
		"a name before the key":     {"key = " + canary, "the key alone, in one line"},
		"what an editor adds first": {"\ufeff" + canary, "the key alone, in one line"},
	} {
		if err := os.WriteFile(file, []byte(c.held), 0o600); err != nil {
			t.Fatal(err)
		}
		for where, s := range map[string]Source{"credential_file": fromFile, "credential_env": fromEnv} {
			key, err := s.Key(func(variable string) string { return map[string]string{"NCBI_API_KEY": c.held}[variable] })
			if c.says == "" && (err != nil || key.Reveal() != canary) {
				t.Errorf("%s with %s: %v", where, name, err)
			}
			if c.says != "" && (err == nil || !strings.HasPrefix(err.Error(), where+": ") || !strings.Contains(err.Error(), c.says) || strings.Contains(err.Error(), "CANARY")) {
				t.Errorf("%s with %s: %v", where, name, err)
			}
		}
	}
	if err := os.WriteFile(file, []byte(strings.Repeat("k", maxKeyBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := fromFile.Key(os.Getenv); err == nil {
		t.Error("a file that is no key was taken")
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if _, err := fromFile.Key(os.Getenv); !errors.Is(err, os.ErrNotExist) || strings.Contains(err.Error(), "CANARY") {
		t.Errorf("a file that is not there: %v", err)
	}
	if fsaccess.Reveal(fromFile.CredentialFile.Raw) != file {
		t.Error("the file is another one")
	}
}
