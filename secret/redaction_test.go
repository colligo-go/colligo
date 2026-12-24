package secret_test

import (
	"encoding/json"
	"fmt"
	"go/types"
	"reflect"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/tools/go/packages"

	"github.com/colligo-go/colligo/acquire"
	"github.com/colligo-go/colligo/config"
	"github.com/colligo-go/colligo/custody"
	"github.com/colligo-go/colligo/diagnoses"
	"github.com/colligo-go/colligo/downloader"
	"github.com/colligo-go/colligo/facts"
	"github.com/colligo-go/colligo/fetch"
	"github.com/colligo-go/colligo/logf"
	"github.com/colligo-go/colligo/manifest"
	"github.com/colligo-go/colligo/model"
	jsonout "github.com/colligo-go/colligo/render/json"
	"github.com/colligo-go/colligo/samplesheet"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/store"
	"github.com/colligo-go/colligo/verifier"
)

const sentinel = "SENTINEL-RESTRICTED-7f3a"

var domainTypes = map[string]reflect.Type{
	"secret.Name":                  reflect.TypeOf(secret.Name{}),
	"secret.Endpoint":              reflect.TypeOf(secret.Endpoint{}),
	"secret.Secret":                reflect.TypeOf(secret.Secret{}),
	"logf.Field":                   reflect.TypeOf(logf.Field{}),
	"logf.Logger":                  reflect.TypeOf(logf.Logger{}),
	"model.Fact":                   reflect.TypeOf(model.Fact{}),
	"model.Assertion":              reflect.TypeOf(model.Assertion{}),
	"model.Severity":               reflect.TypeOf(model.Severity("")),
	"model.Status":                 reflect.TypeOf(model.Status("")),
	"model.Artifact":               reflect.TypeOf(model.Artifact{}),
	"model.Experiment":             reflect.TypeOf(model.Experiment{}),
	"model.RunCounts":              reflect.TypeOf(model.RunCounts{}),
	"model.Sample":                 reflect.TypeOf(model.Sample{}),
	"model.RawResponse":            reflect.TypeOf(model.RawResponse{}),
	"model.ValidationIssue":        reflect.TypeOf(model.ValidationIssue{}),
	"model.SourceError":            reflect.TypeOf(model.SourceError{}),
	"model.SourceErrorKind":        reflect.TypeOf(model.SourceErrorKind("")),
	"model.NotFoundError":          reflect.TypeOf(model.NotFoundError{}),
	"facts.Options":                reflect.TypeOf(facts.Options{}),
	"facts.Result":                 reflect.TypeOf(facts.Result{}),
	"facts.GroupHasher":            reflect.TypeOf(facts.GroupHasher{}),
	"verifier.Expected":            reflect.TypeOf(verifier.Expected{}),
	"verifier.Options":             reflect.TypeOf(verifier.Options{}),
	"verifier.FileReport":          reflect.TypeOf(verifier.FileReport{}),
	"verifier.Report":              reflect.TypeOf(verifier.Report{}),
	"verifier.Identification":      reflect.TypeOf(verifier.Identification{}),
	"verifier.IdentifyReport":      reflect.TypeOf(verifier.IdentifyReport{}),
	"verifier.Declaration":         reflect.TypeOf(verifier.Declaration{}),
	"verifier.SourceReport":        reflect.TypeOf(verifier.SourceReport{}),
	"verifier.RunReport":           reflect.TypeOf(verifier.RunReport{}),
	"verifier.RunFile":             reflect.TypeOf(verifier.RunFile{}),
	"verifier.RunTotals":           reflect.TypeOf(verifier.RunTotals{}),
	"verifier.Progress":            reflect.TypeOf(verifier.Progress{}),
	"verifier.IdentifyOption":      reflect.TypeOf(verifier.IdentifyOption(nil)),
	"verifier.Fetch":               reflect.TypeOf(verifier.Fetch(nil)),
	"verifier.FetchError":          reflect.TypeOf(verifier.FetchError{}),
	"manifest.Tool":                reflect.TypeOf(manifest.Tool{}),
	"manifest.Certificate":         reflect.TypeOf(manifest.Certificate{}),
	"diagnoses.Entry":              reflect.TypeOf(diagnoses.Entry{}),
	"diagnoses.Values":             reflect.TypeOf(diagnoses.Values{}),
	"diagnoses.Explanation":        reflect.TypeOf(diagnoses.Explanation{}),
	"downloader.Downloader":        reflect.TypeOf(downloader.Downloader{}),
	"downloader.StateFile":         reflect.TypeOf(downloader.StateFile{}),
	"downloader.AIMD":              reflect.TypeOf(downloader.AIMD{}),
	"downloader.Lease":             reflect.TypeOf(downloader.Lease{}),
	"downloader.Request":           reflect.TypeOf(downloader.Request{}),
	"downloader.Result":            reflect.TypeOf(downloader.Result{}),
	"downloader.Option":            reflect.TypeOf(downloader.Option(nil)),
	"downloader.Clock":             reflect.TypeOf((*downloader.Clock)(nil)).Elem(),
	"downloader.Logger":            reflect.TypeOf((*downloader.Logger)(nil)).Elem(),
	"downloader.Journal":           reflect.TypeOf((*downloader.Journal)(nil)).Elem(),
	"downloader.Durability":        reflect.TypeOf(downloader.Durability(0)),
	"downloader.Event":             reflect.TypeOf(downloader.Event{}),
	"downloader.State":             reflect.TypeOf(downloader.State{}),
	"downloader.AIMDOption":        reflect.TypeOf(downloader.AIMDOption(nil)),
	"downloader.JournalError":      reflect.TypeOf(downloader.JournalError{}),
	"downloader.TransitionError":   reflect.TypeOf(downloader.TransitionError{}),
	"downloader.DiskError":         reflect.TypeOf(downloader.DiskError{}),
	"downloader.DiskSpaceError":    reflect.TypeOf(downloader.DiskSpaceError{}),
	"downloader.MagicError":        reflect.TypeOf(downloader.MagicError{}),
	"downloader.FinalExistsError":  reflect.TypeOf(downloader.FinalExistsError{}),
	"downloader.PartExistsError":   reflect.TypeOf(downloader.PartExistsError{}),
	"downloader.IncompleteError":   reflect.TypeOf(downloader.IncompleteError{}),
	"downloader.SizeUnknownError":  reflect.TypeOf(downloader.SizeUnknownError{}),
	"downloader.SizeChangedError":  reflect.TypeOf(downloader.SizeChangedError{}),
	"downloader.DeclaredSizeError": reflect.TypeOf(downloader.DeclaredSizeError{}),
	"downloader.ChecksumError":     reflect.TypeOf(downloader.ChecksumError{}),
	"downloader.RootMismatchError": reflect.TypeOf(downloader.RootMismatchError{}),
	"downloader.AbandonedError":    reflect.TypeOf(downloader.AbandonedError{}),
	"downloader.StateError":        reflect.TypeOf(downloader.StateError{}),
	"downloader.RecheckError":      reflect.TypeOf(downloader.RecheckError{}),
	"downloader.StaleError":        reflect.TypeOf(downloader.StaleError{}),
	"downloader.LowSpaceError":     reflect.TypeOf(downloader.LowSpaceError{}),
	"downloader.SpaceGuard":        reflect.TypeOf(downloader.SpaceGuard{}),
	"verifier.Computed":            reflect.TypeOf(verifier.Computed{}),
	"manifest.LockEntry":           reflect.TypeOf(manifest.LockEntry{}),
	"samplesheet.Entry":            reflect.TypeOf(samplesheet.Entry{}),
	"samplesheet.FormatError":      reflect.TypeOf(samplesheet.FormatError{}),
	"samplesheet.Reference":        reflect.TypeOf(samplesheet.Reference{}),
	"samplesheet.Row":              reflect.TypeOf(samplesheet.Row{}),
	"samplesheet.Sheet":            reflect.TypeOf(samplesheet.Sheet{}),
	"acquire.BusyError":            reflect.TypeOf(acquire.BusyError{}),
	"acquire.Excluded":             reflect.TypeOf(acquire.Excluded{}),
	"acquire.File":                 reflect.TypeOf(acquire.File{}),
	"acquire.Kept":                 reflect.TypeOf(acquire.Kept{}),
	"acquire.NameError":            reflect.TypeOf(acquire.NameError{}),
	"acquire.Options":              reflect.TypeOf(acquire.Options{}),
	"acquire.Result":               reflect.TypeOf(acquire.Result{}),
	"custody.Custody":              reflect.TypeOf(custody.Custody("")),
	"custody.ExperimentSummary":    reflect.TypeOf(custody.ExperimentSummary{}),
	"custody.FileCustody":          reflect.TypeOf(custody.FileCustody{}),
	"custody.Report":               reflect.TypeOf(custody.Report{}),
	"custody.SampleSummary":        reflect.TypeOf(custody.SampleSummary{}),
	"custody.SupersededFile":       reflect.TypeOf(custody.SupersededFile{}),
	"custody.StatusOptions":        reflect.TypeOf(custody.StatusOptions{}),
	"custody.FileResult":           reflect.TypeOf(custody.FileResult{}),
	"custody.Mode":                 reflect.TypeOf(custody.Mode(0)),
	"custody.Options":              reflect.TypeOf(custody.Options{}),
	"custody.Outcome":              reflect.TypeOf(custody.Outcome("")),
	"custody.Result":               reflect.TypeOf(custody.Result{}),
	"fetch.SourceSetError":         reflect.TypeOf(fetch.SourceSetError{}),
	"fetch.Asset":                  reflect.TypeOf(fetch.Asset{}),
	"fetch.Options":                reflect.TypeOf(fetch.Options{}),
	"fetch.ReplacedError":          reflect.TypeOf(fetch.ReplacedError{}),
	"fetch.Request":                reflect.TypeOf(fetch.Request{}),
	"fetch.Result":                 reflect.TypeOf(fetch.Result{}),
	"fetch.SourceFailedError":      reflect.TypeOf(fetch.SourceFailedError{}),
	"fetch.SwappedError":           reflect.TypeOf(fetch.SwappedError{}),
	"fetch.UnconfirmedError":       reflect.TypeOf(fetch.UnconfirmedError{}),
	"json.Download":                reflect.TypeOf(jsonout.Download{}),
	"json.Excluded":                reflect.TypeOf(jsonout.Excluded{}),
	"json.GetDocument":             reflect.TypeOf(jsonout.GetDocument{}),
	"json.Kept":                    reflect.TypeOf(jsonout.Kept{}),
	"config.Cache":                 reflect.TypeOf(config.Cache{}),
	"config.ClassificationError":   reflect.TypeOf(config.ClassificationError{}),
	"config.Config":                reflect.TypeOf(config.Config{}),
	"config.CredentialError":       reflect.TypeOf(config.CredentialError{}),
	"config.Download":              reflect.TypeOf(config.Download{}),
	"config.EnvError":              reflect.TypeOf(config.EnvError{}),
	"config.Experiment":            reflect.TypeOf(config.Experiment{}),
	"config.Flags":                 reflect.TypeOf(config.Flags{}),
	"config.KeyError":              reflect.TypeOf(config.KeyError{}),
	"config.Reference":             reflect.TypeOf(config.Reference{}),
	"config.Results":               reflect.TypeOf(config.Results{}),
	"config.Source":                reflect.TypeOf(config.Source{}),
	"config.Study":                 reflect.TypeOf(config.Study{}),
	"config.SyntaxError":           reflect.TypeOf(config.SyntaxError{}),
	"config.Upstream":              reflect.TypeOf(config.Upstream{}),
	"config.Verify":                reflect.TypeOf(config.Verify{}),
	"store.Baseline":               reflect.TypeOf(store.Baseline{}),
	"store.BusyError":              reflect.TypeOf(store.BusyError{}),
	"store.Change":                 reflect.TypeOf(store.Change{}),
	"store.Declared":               reflect.TypeOf(store.Declared{}),
	"store.ExperimentRecord":       reflect.TypeOf(store.ExperimentRecord{}),
	"store.OpenDiscrepancy":        reflect.TypeOf(store.OpenDiscrepancy{}),
	"store.SetChange":              reflect.TypeOf(store.SetChange{}),
	"store.SetMember":              reflect.TypeOf(store.SetMember{}),
	"store.FileRecord":             reflect.TypeOf(store.FileRecord{}),
	"store.Finding":                reflect.TypeOf(store.Finding{}),
	"store.ContractError":          reflect.TypeOf(store.ContractError{}),
	"store.ExperimentRef":          reflect.TypeOf(store.ExperimentRef{}),
	"store.ReferenceAsset":         reflect.TypeOf(store.ReferenceAsset{}),
	"store.Discrepancy":            reflect.TypeOf(store.Discrepancy{}),
	"store.Experiment":             reflect.TypeOf(store.Experiment{}),
	"store.File":                   reflect.TypeOf(store.File{}),
	"store.FileID":                 reflect.TypeOf(store.FileID("")),
	"store.Filesystem":             reflect.TypeOf(store.Filesystem{}),
	"store.Interruption":           reflect.TypeOf(store.Interruption{}),
	"store.Journal":                reflect.TypeOf(store.Journal{}),
	"store.JournalMode":            reflect.TypeOf(store.JournalMode("")),
	"store.OpenError":              reflect.TypeOf(store.OpenError{}),
	"store.Option":                 reflect.TypeOf(store.Option(nil)),
	"store.PragmaError":            reflect.TypeOf(store.PragmaError{}),
	"store.Redeclaration":          reflect.TypeOf(store.Redeclaration{}),
	"store.Run":                    reflect.TypeOf(store.Run{}),
	"store.RunMeta":                reflect.TypeOf(store.RunMeta{}),
	"store.Sample":                 reflect.TypeOf(store.Sample{}),
	"store.SampleID":               reflect.TypeOf(store.SampleID("")),
	"store.SchemaError":            reflect.TypeOf(store.SchemaError{}),
	"store.Source":                 reflect.TypeOf(store.Source{}),
	"store.Store":                  reflect.TypeOf(store.Store{}),
	"store.WriteError":             reflect.TypeOf(store.WriteError{}),
}

func TestEveryExportedDomainTypeIsCovered(t *testing.T) {
	cfg := &packages.Config{Mode: packages.NeedName | packages.NeedTypes, Dir: ".."}
	pkgs, err := packages.Load(cfg, "./secret", "./logf", "./model", "./facts", "./verifier", "./manifest", "./diagnoses", "./downloader", "./acquire", "./samplesheet", "./render/json", "./store", "./config", "./fetch", "./custody")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range pkgs {
		scope := p.Types.Scope()
		for _, n := range scope.Names() {
			tn, ok := scope.Lookup(n).(*types.TypeName)
			if !ok || !tn.Exported() {
				continue
			}
			key := p.Name + "." + n
			if _, ok := domainTypes[key]; !ok {
				t.Errorf("%s is exported but not in the redaction test: add it to domainTypes", key)
			}
		}
	}
}

func settable(v reflect.Value) reflect.Value {
	if v.CanSet() {
		return v
	}
	return reflect.NewAt(v.Type(), unsafe.Pointer(v.UnsafeAddr())).Elem()
}

var (
	nameType     = reflect.TypeOf(secret.Name{})
	endpointType = reflect.TypeOf(secret.Endpoint{})
	secretType   = reflect.TypeOf(secret.Secret{})
)

func plant(v reflect.Value, depth int) {
	if depth > 5 {
		return
	}
	v = settable(v)
	switch v.Type() {
	case nameType:
		v.Set(reflect.ValueOf(secret.RestrictedNameForTest("/clinic/"+sentinel+".fastq.gz", "0a1b2c3d4e5f6a7b")))
		return
	case endpointType:
		v.Set(reflect.ValueOf(secret.RestrictedEndpointForTest("https://dbgap.example/" + sentinel + "?token=" + sentinel)))
		return
	case secretType:
		v.Set(reflect.ValueOf(secret.SecretForTest(sentinel)))
		return
	}
	switch v.Kind() {
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			plant(v.Field(i), depth+1)
		}
	case reflect.Pointer:
		if v.IsNil() {
			v.Set(reflect.New(v.Type().Elem()))
		}
		plant(v.Elem(), depth+1)
	case reflect.Slice:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return
		}
		s := reflect.MakeSlice(v.Type(), 1, 1)
		plant(s.Index(0), depth+1)
		v.Set(s)
	case reflect.Interface:
		if v.NumMethod() == 0 {
			v.Set(reflect.ValueOf(secret.RestrictedNameForTest("/clinic/"+sentinel, "0a1b2c3d4e5f6a7b")))
		}
	}
}

func TestNoExportedTypeLeaksASecretValue(t *testing.T) {
	for key, typ := range domainTypes {
		ptr := reflect.New(typ)
		plant(ptr.Elem(), 0)
		for _, operand := range []any{ptr.Elem().Interface(), ptr.Interface()} {
			for _, verb := range []string{"%v", "%s", "%+v", "%#v"} {
				if out := fmt.Sprintf(verb, operand); strings.Contains(out, sentinel) {
					t.Errorf("%s with %s leaks: %s", key, verb, out)
				}
			}
			if out, err := json.Marshal(operand); err == nil && strings.Contains(string(out), sentinel) {
				t.Errorf("%s with json.Marshal leaks: %s", key, out)
			}
		}
	}
}
