package secret_test

import (
	"encoding/hex"
	"fmt"
	"go/types"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"

	"github.com/colligo-go/colligo/secret"
)

const module = "github.com/colligo-go/colligo"

func hasMethod(t types.Type, name string) bool {
	found, _, _ := types.LookupFieldOrMethod(t, false, nil, name)
	_, isMethod := found.(*types.Func)
	return isMethod
}

func printsItself(t types.Type) bool {
	return hasMethod(t, "Format") || (hasMethod(t, "String") || hasMethod(t, "Error")) && hasMethod(t, "GoString")
}

func isSecret(t types.Type) bool {
	named, ok := t.(*types.Named)
	if !ok || named.Obj().Pkg() == nil || named.Obj().Pkg().Path() != module+"/secret" {
		return false
	}
	switch named.Obj().Name() {
	case "Name", "Endpoint":
		return true
	}
	return false
}

func printedRaw(t types.Type, hidden bool, at string) []string {
	if isSecret(t) {
		if hidden {
			return []string{at}
		}
		return nil
	}
	if !hidden && printsItself(t) {
		return nil
	}
	switch u := t.Underlying().(type) {
	case *types.Struct:
		var out []string
		for f := range u.Fields() {
			out = append(out, printedRaw(f.Type(), hidden || !f.Exported(), at+"."+f.Name())...)
		}
		return out
	case *types.Slice:
		return printedRaw(u.Elem(), hidden, at+"[]")
	case *types.Array:
		return printedRaw(u.Elem(), hidden, at+"[]")
	case *types.Map:
		return append(printedRaw(u.Key(), hidden, at+"{key}"), printedRaw(u.Elem(), hidden, at+"{value}")...)
	}
	return nil
}

func TestNoExportedTypePrintsASecretValueRaw(t *testing.T) {
	pkgs, err := packages.Load(&packages.Config{Mode: packages.NeedName | packages.NeedTypes | packages.NeedImports | packages.NeedDeps, Dir: ".."}, "./...")
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, p := range pkgs {
		if p.Name == "sourcetest" {
			continue
		}
		scope := p.Types.Scope()
		for _, n := range scope.Names() {
			declared, ok := scope.Lookup(n).(*types.TypeName)
			if !ok || !declared.Exported() || declared.IsAlias() || isSecret(declared.Type()) {
				continue
			}
			seen++
			for _, at := range printedRaw(declared.Type(), false, n) {
				t.Errorf("%s: fmt prints %s raw, because it is behind an unexported field: give the type String and GoString", strings.TrimPrefix(p.PkgPath, module+"/"), at)
			}
		}
	}
	if seen < 200 {
		t.Fatalf("only %d types were looked at", seen)
	}
}

type holder struct {
	key  secret.Secret
	Keys []secret.Secret
	of   map[string]secret.Secret
}

func TestNoVerbOfFmtShowsTheValueOfASecret(t *testing.T) {
	const canary = "CANARY-KEY"
	key := secret.NewSecret(canary)
	h := holder{key: key, Keys: []secret.Secret{key}, of: map[string]secret.Secret{"ncbi": key}}
	for _, verb := range strings.Fields("v +v #v s +s #s q +q #q x X #x d t b o c U e g p T w") {
		for _, v := range []any{key, &key, h, &h, []any{h}} {
			text := fmt.Sprintf("%"+verb, v)
			if strings.Contains(text, canary) || strings.Contains(strings.ToLower(text), hex.EncodeToString([]byte(canary))) {
				t.Errorf("%%%s of a %T shows the value: %s", verb, v, text)
			}
		}
	}
	if key.Reveal() != canary || (secret.Secret{}).Reveal() != "" {
		t.Error("the value is not the one given")
	}
}

type careless struct {
	name secret.Name
	List []secret.Name
}

func TestFmtPrintsAnUnexportedFieldRaw(t *testing.T) {
	name := secret.RestrictedNameForTest("/clinic/patient-7.fastq.gz", "0a1b2c3d4e5f6a7b")
	if out := fmt.Sprintf("%v", careless{List: []secret.Name{name}}); strings.Contains(out, "patient-7") {
		t.Errorf("an exported field prints itself: %s", out)
	}
	if out := fmt.Sprintf("%v", careless{name: name}); !strings.Contains(out, "patient-7") {
		t.Errorf("fmt no longer prints an unexported field raw (%s), so the rule above may be relaxed", out)
	}
}
