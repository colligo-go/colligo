package request

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

type site struct {
	id        string
	hosts     []string
	accession *regexp.Regexp
	inFile    *regexp.Regexp
	copyAgain string
}

var (
	ena = site{
		id:        "ena",
		hosts:     []string{"www.ebi.ac.uk", "ebi.ac.uk"},
		accession: regexp.MustCompile(`^[A-Z]{2,6}[0-9]+$`),
		inFile:    regexp.MustCompile(`^([EDS]RR[0-9]+)(?:[._-]|$)`),
		copyAgain: "open the record of a run or study and copy that address, or write ena:<accession>",
	}
	encode = site{
		id:        "encode",
		hosts:     []string{"www.encodeproject.org", "encodeproject.org"},
		accession: regexp.MustCompile(`^ENC[A-Z]{2}[0-9]{3}[A-Z]{3}$`),
		inFile:    regexp.MustCompile(`^(ENCFF[0-9]{3}[A-Z]{3})(?:[._-]|$)`),
		copyAgain: "open the page of the experiment and copy that address, or write encode:<experiment>",
	}
	sites = []site{ena, encode}
)

// ParseSource reads the value of --source: ena:<accession>, encode:<experiment>,
// the address of a page of one of the two, or ena alone, which deduces the
// accession from the files. Provenance records which.
func ParseSource(value string, files []File) (SourceRef, error) {
	value = strings.TrimSpace(value)
	if looksLikeAddress(value) {
		return fromLink(value)
	}
	id, accession, hasAccession := strings.Cut(value, ":")
	id = strings.ToLower(strings.TrimSpace(id))
	accession = strings.TrimSpace(accession)
	switch {
	case id == "":
		return SourceRef{}, usage("--source takes ena:<accession>, encode:<experiment>, the address of a page of one of the two, or ena alone to deduce the accession from the file names")
	case id != ena.id && id != encode.id:
		return SourceRef{}, usage("unknown source %q; the ones today are ena, which also takes a number of GEO, as in ena:GSE12345, and encode", id)
	case id == encode.id && accession == "":
		return SourceRef{}, usage("--source encode: the name of a file does not say its experiment; write --source encode:<experiment>, with the ENCSR number that the page of the file names")
	case !hasAccession:
		return deduce(files)
	case accession == "":
		return SourceRef{}, usage("--source ena: needs an accession after the colon; write --source ena alone to deduce it from the file names")
	}
	ref := SourceRef{ID: id, Accession: strings.ToUpper(accession)}
	if ref.Accession != accession {
		ref.Provenance = Normalized
	}
	return ref, nil
}

func looksLikeAddress(value string) bool {
	lower := strings.ToLower(value)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return true
	}
	return slices.ContainsFunc(sites, func(s site) bool {
		return slices.ContainsFunc(s.hosts, func(host string) bool { return strings.HasPrefix(lower, host+"/") })
	})
}

func fromLink(value string) (SourceRef, error) {
	if !strings.Contains(value, "://") {
		value = "https://" + value
	}
	u, err := url.Parse(value)
	if err != nil || u.Hostname() == "" {
		return SourceRef{}, usage("--source: the address is not valid; copy it again, or write ena:<accession> or encode:<experiment>")
	}
	host := strings.ToLower(u.Hostname())
	i := slices.IndexFunc(sites, func(s site) bool { return slices.Contains(s.hosts, host) })
	if i < 0 {
		return SourceRef{}, usage("--source: %s is not an ENA address, nor one of ENCODE; give one of www.ebi.ac.uk/ena or of www.encodeproject.org, or write ena:<accession> or encode:<experiment>", host)
	}
	from := sites[i]
	if from.id == ena.id && !strings.HasPrefix(u.Path, "/ena/") {
		return SourceRef{}, usage("--source: this EBI address is not a page of the ENA (it must start with www.ebi.ac.uk/ena/); copy the address of the record or write ena:<accession>")
	}
	var found []string
	for _, segment := range strings.Split(u.Path, "/") {
		segment, _, _ = strings.Cut(segment, "&")
		candidate := strings.ToUpper(segment)
		if from.accession.MatchString(candidate) && !slices.Contains(found, candidate) {
			found = append(found, candidate)
		}
	}
	switch len(found) {
	case 0:
		return SourceRef{}, usage("--source: no accession found in the address; %s", from.copyAgain)
	case 1:
		return SourceRef{ID: from.id, Accession: found[0], Provenance: FromLink}, nil
	}
	return SourceRef{}, usage("--source: the address holds more than one accession (%s); write %s:<accession> with the one you mean", strings.Join(found, ", "), from.id)
}

func deduce(files []File) (SourceRef, error) {
	if len(files) == 0 {
		return SourceRef{}, usage("--source ena: there are no files to deduce the accession from; give the files or write --source ena:<accession>")
	}
	runs, unnamed := runsIn(files, ena.inFile)
	switch {
	case len(unnamed) > 0:
		return SourceRef{}, usage("--source ena: the accession cannot be deduced because %s no run accession (ERR, SRR or DRR followed by digits); write --source ena:<accession>", describeNames(unnamed))
	case len(runs) > 1:
		return SourceRef{}, usage("--source ena: the files belong to %d runs (%s), so Colligo cannot tell which to compare them with. Write --source ena:<accession> with one run, or with the study that holds them all", len(runs), strings.Join(runs, ", "))
	}
	return SourceRef{ID: ena.id, Accession: runs[0], Provenance: Deduced}, nil
}

// Runs returns the run accessions of the source asked, or of the ENA when none
// is, that the file names carry, each once. A restricted name shows none, so its
// run is never asked about.
func (r Request) Runs() []string {
	from := ena
	if r.Source != nil && r.Source.ID == encode.id {
		from = encode
	}
	runs, _ := runsIn(r.Files, from.inFile)
	return runs
}

func runsIn(files []File, inFile *regexp.Regexp) (runs, unnamed []string) {
	for _, f := range files {
		base := f.Name.Base().String()
		match := inFile.FindStringSubmatch(base)
		switch {
		case match == nil:
			unnamed = append(unnamed, base)
		case !slices.Contains(runs, match[1]):
			runs = append(runs, match[1])
		}
	}
	return runs, unnamed
}

func describeNames(names []string) string {
	if len(names) == 1 {
		return names[0] + " carries"
	}
	shown := names[:min(len(names), 3)]
	out := strings.Join(shown, ", ")
	if len(names) > len(shown) {
		out += ", ..."
	}
	return fmt.Sprintf("%d files (%s) carry", len(names), out)
}
