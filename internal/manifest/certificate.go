// Package manifest writes what a third party can verify without the study: the
// certificate of one file, and the manifest of all a study holds.
package manifest

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/colligo-go/colligo/internal/buildinfo"
	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
)

const (
	CertificateSchemaVersion = 1
	CertificateSuffix        = ".colligo-cert.json"
)

type Tool struct {
	Version string `json:"version"`
	GitSHA  string `json:"git_sha"`
}

type Certificate struct {
	SchemaVersion int               `json:"schema_version"`
	Tool          Tool              `json:"tool"`
	Size          int64             `json:"size"`
	BLAKE3Root    string            `json:"blake3_root"`
	GroupSize     int64             `json:"group_size"`
	MD5           string            `json:"md5"`
	SHA256        string            `json:"sha256"`
	Facts         []model.Fact      `json:"facts"`
	Assertions    []model.Assertion `json:"assertions"`
}

var factsWithoutNames = []string{"digests", "structure", "records", "read_order", "barcode"}

func factsToShow(f *verifier.FileReport) []model.Fact {
	if !f.Name.Restricted() {
		return f.Result.Facts
	}
	return slices.DeleteFunc(slices.Clone(f.Result.Facts), func(fact model.Fact) bool {
		return !slices.Contains(factsWithoutNames, fact.Kind)
	})
}

// FromReport is the certificate of a file read in full. The one of a
// restricted file leaves out the facts that hold names of its content.
func FromReport(f *verifier.FileReport) Certificate {
	return Certificate{
		SchemaVersion: CertificateSchemaVersion,
		Tool:          Tool{Version: buildinfo.Version(), GitSHA: buildinfo.GitSHA()},
		Size:          f.Size,
		BLAKE3Root:    f.BLAKE3,
		GroupSize:     facts.GroupSize,
		MD5:           f.MD5,
		SHA256:        f.SHA256,
		Facts:         factsToShow(f),
		Assertions:    f.Assertions,
	}
}

// Certifiable reports whether the file was read in full, which is what a
// certificate attests.
func Certifiable(f *verifier.FileReport) bool {
	return f.Status != verifier.StatusUnreadable && f.Status != verifier.StatusQuick && f.BLAKE3 != ""
}

func Write(f *verifier.FileReport) error {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetIndent("", "  ")
	if err := enc.Encode(FromReport(f)); err != nil {
		return err
	}
	return fsaccess.WriteAtomically(fsaccess.OS{}, f.Name.WithSuffix(CertificateSuffix), out.Bytes())
}
