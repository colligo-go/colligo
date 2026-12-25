package verifier

import (
	"context"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/md5sum"
	"github.com/colligo-go/colligo/secret"
)

// CheckMD5List checks files against the lines of a list, each read once: the
// MD5 that the list gives, and all that check looks at. A file that no line
// names has its checksum_mismatch skipped by NotListed.
func CheckMD5List(ctx context.Context, names []secret.Name, list []md5sum.Entry, opts Options) (Report, error) {
	listed := map[fsaccess.Key]string{}
	for _, e := range list {
		listed[fsaccess.KeyOf(e.Name.Raw)] = e.MD5
	}
	expected := make([]Expected, len(names))
	for i, name := range names {
		expected[i].MD5 = listed[fsaccess.KeyOf(name.Raw)]
	}
	report, err := checkListed(ctx, names, expected, opts)
	report.FromMD5List, report.ListedElsewhere = true, len(list)
	for i, f := range report.Files {
		switch {
		case expected[i].MD5 != "":
			report.ListedElsewhere--
		case f.Status != StatusUnreadable:
			f.Assertions = append(f.Assertions, skipped([]string{diagnoses.ChecksumMismatch}, NotListed)...)
		}
	}
	return report, err
}
