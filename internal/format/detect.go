package format

import (
	"bytes"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/secret"
)

var (
	gzipMagic   = []byte{0x1f, 0x8b}
	sraMagic    = []byte("NCBI.sra")
	bamMagic    = []byte("BAM\x01")
	cramMagic   = []byte("CRAM")
	vcfMagic    = []byte("##fileformat=")
	zipMagic    = []byte("PK\x03\x04")
	zipEmptyEnd = []byte("PK\x05\x06")
	bgzfEOF     = []byte{
		0x1f, 0x8b, 0x08, 0x04, 0x00, 0x00, 0x00, 0x00, 0x00, 0xff, 0x06, 0x00, 0x42, 0x43, 0x02, 0x00,
		0x1b, 0x00, 0x03, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	}
)

var (
	samHeader    = regexp.MustCompile(`^@(?:HD|SQ|RG|PG|CO)\t`)
	gtfHeader    = regexp.MustCompile(`^(?:##gff-version|#{1,2}gtf-version|##sequence-region|#!gen(?:ome|ebuild)-|##(?:description|provider|contact|format): )`)
	featureStart = regexp.MustCompile(`^[^\t]+\t[^\t]*\t[^\t]*\t[0-9]+\t[0-9]+\t[^\t]*\t[-+.?]\t`)
)

func BGZFEOFBlock() []byte { return append([]byte(nil), bgzfEOF...) }

func DetectContainer(head []byte) string {
	if !bytes.HasPrefix(head, gzipMagic) {
		return ContainerNone
	}
	if len(head) >= 18 && head[3]&0x04 != 0 {
		xlen := int(head[10]) | int(head[11])<<8
		extra := head[12:]
		if len(extra) > xlen {
			extra = extra[:xlen]
		}
		for len(extra) >= 4 {
			slen := int(extra[2]) | int(extra[3])<<8
			if extra[0] == 'B' && extra[1] == 'C' && slen == 2 {
				return ContainerBgzf
			}
			if 4+slen > len(extra) {
				break
			}
			extra = extra[4+slen:]
		}
	}
	return ContainerGzip
}

// DetectContent names the content that starts head. It also knows files people
// hand it by mistake, such as an SRA archive or an alignment, so that the
// report can say what the file is.
func DetectContent(head []byte) string {
	switch {
	case bytes.HasPrefix(head, sraMagic):
		return ContentSRA
	case bytes.HasPrefix(head, bamMagic):
		return ContentBAM
	case bytes.HasPrefix(head, cramMagic):
		return ContentCRAM
	case bytes.HasPrefix(head, zipMagic), bytes.HasPrefix(head, zipEmptyEnd):
		return ContentZIP
	}
	head = bytes.TrimPrefix(head, utf8BOM)
	trimmed := bytes.TrimLeft(head, " \t\r\n")
	if len(trimmed) == 0 {
		return ContentUnknown
	}
	switch {
	case trimmed[0] == '<':
		return ContentHTML
	case samHeader.Match(trimmed):
		return ContentSAM
	case trimmed[0] == '@':
		return ContentFastq
	case trimmed[0] == '>':
		return ContentFasta
	case isGTF(trimmed):
		return ContentGTF
	}
	return ContentUnknown
}

func isGTF(head []byte) bool {
	for text := head; len(text) > 0; {
		line, rest, _ := bytes.Cut(text, []byte{'\n'})
		if gtfHeader.Match(line) {
			return true
		}
		if line = bytes.TrimSuffix(line, []byte{'\r'}); len(line) > 0 && line[0] != '#' {
			return featureStart.Match(line)
		}
		text = rest
	}
	return len(head) >= sniffContentBytes && !bytes.HasPrefix(head, vcfMagic)
}

func baseOf(name secret.Name) string { return fsaccess.Reveal(name.Base().Raw) }

// FromName infers container and content from a file name. The result is
// only a hint: content always wins, and divergence is advisory.
func FromName(name secret.Name) (container, content string) {
	base := strings.ToLower(baseOf(name))
	container = ContainerNone
	switch {
	case strings.HasSuffix(base, ".bgz"):
		container = ContainerBgzf
		base = strings.TrimSuffix(base, ".bgz")
	case strings.HasSuffix(base, ".gz"):
		container = ContainerGzip
		base = strings.TrimSuffix(base, ".gz")
	}
	switch filepath.Ext(base) {
	case ".fastq", ".fq":
		content = ContentFastq
	case ".fasta", ".fa", ".fna":
		content = ContentFasta
	case ".gtf":
		content = ContentGTF
	}
	return container, content
}

// Declared is the format that a file is held to: the one that its source says,
// when no extractor reads it, such as bam, or else the one that its name says.
func Declared(name secret.Name, said string) string {
	if Unread(said) {
		return said
	}
	container, content := FromName(name)
	if container != ContainerNone {
		return container
	}
	return content
}
