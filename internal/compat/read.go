package compat

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strconv"
	"unicode/utf8"

	"github.com/klauspost/compress/gzip"

	"github.com/colligo-go/colligo/internal/format"
	"github.com/colligo-go/colligo/internal/identity"
)

const (
	FormatIndex = "fai"
	FormatVCF   = "vcf"
	FormatBED   = "bed"
)

const (
	bufferSize      = 64 << 10
	sniffSize       = 4096
	maxSequences    = 1 << 20
	maxLabelBytes   = 64 << 10
	maxLabelsBytes  = 64 << 20
	bamMagicSize    = 4
	gtfColumns      = 9
	minIndexColumns = 5
	minBEDColumns   = 3
)

var vcfMagic = []byte("##fileformat=VCF")

// InvalidError is a file whose coordinate system cannot be told from its
// content: it is damaged, it is not what it seems, or its format has none.
type InvalidError struct{ Reason string }

func (e *InvalidError) Error() string { return e.Reason }

func invalid(layout string, args ...any) error {
	return &InvalidError{Reason: fmt.Sprintf(layout, args...)}
}

type watched struct {
	io.Reader
	failure error
}

func (w *watched) Read(p []byte) (int, error) {
	n, err := w.Reader.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		w.failure = err
	}
	return n, err
}

// Read takes the coordinate system out of a file, compressed or not. table is
// FormatIndex, FormatBED or empty: those two are lines of numbers that do not
// tell them apart. An error is an *InvalidError or the one of src.
func Read(src io.Reader, table string) (System, error) {
	source := &watched{Reader: src}
	system, err := read(source, table)
	if source.failure != nil {
		return System{}, source.failure
	}
	var known *InvalidError
	if err != nil && !errors.As(err, &known) {
		return System{}, invalid("its content is damaged or cut short: %v", err)
	}
	if err != nil {
		return System{}, err
	}
	if len(system.Sequences) == 0 {
		return System{}, invalid("the %s names no sequence", system.Format)
	}
	return system, nil
}

func read(src io.Reader, table string) (System, error) {
	in := bufio.NewReaderSize(src, bufferSize)
	head, err := peek(in)
	if err != nil {
		return System{}, err
	}
	if format.DetectContainer(head) != format.ContainerNone {
		plain, err := gzip.NewReader(in)
		if err != nil {
			return System{}, err
		}
		in = bufio.NewReaderSize(plain, bufferSize)
		if head, err = peek(in); err != nil {
			return System{}, err
		}
	}
	if len(head) == 0 {
		return System{}, invalid("the file is empty")
	}
	if bytes.HasPrefix(head, vcfMagic) {
		return readVCF(in)
	}
	switch content := format.DetectContent(head); content {
	case format.ContentFasta:
		return readFASTA(in)
	case format.ContentGTF:
		return readGTF(in)
	case format.ContentBAM:
		return readBAM(in)
	case format.ContentUnknown:
	default:
		return System{}, invalid("a %s file is not one that compat reads: give a FASTA, its .fai, a BAM, a VCF, a GTF, a GFF3 or a BED", content)
	}
	switch table {
	case FormatIndex:
		return readIndex(in)
	case FormatBED:
		return readBED(in)
	}
	return System{}, invalid("its content is none that compat knows: a FASTA index is told by its name, .fai, and a BED by .bed")
}

func peek(in *bufio.Reader) ([]byte, error) {
	head, err := in.Peek(sniffSize)
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return head, err
}

type builder struct {
	system System
	seen   map[string]int64
	bytes  int
}

func newBuilder(label string) *builder {
	return &builder{system: System{Format: label}, seen: map[string]int64{}}
}

func (b *builder) add(name []byte, length int64) (repeated bool, err error) {
	if _, ok := b.seen[string(name)]; ok {
		return true, nil
	}
	switch {
	case len(name) == 0:
		return false, invalid("a sequence of the %s has no name", b.system.Format)
	case len(name) > maxLabelBytes:
		return false, invalid("a sequence name is longer than 64 KiB")
	case !utf8.Valid(name):
		return false, invalid("a sequence name is not valid UTF-8")
	case len(b.seen) >= maxSequences || b.bytes+len(name) > maxLabelsBytes:
		return false, invalid("the %s names more sequences than compat compares (1048576, or 64 MiB of names)", b.system.Format)
	}
	label := string(name)
	b.bytes += len(name)
	b.seen[label] = length
	b.system.Sequences = append(b.system.Sequences, Sequence{Label: label, Length: length})
	return false, nil
}

func (b *builder) declare(name []byte, length int64) error {
	repeated, err := b.add(name, length)
	if repeated {
		return invalid("the %s has two sequences with the name %q", b.system.Format, name)
	}
	return err
}

func eachLine(in *bufio.Reader, handle func(prefix []byte, number int64) (more bool, err error)) error {
	for number := int64(1); ; number++ {
		prefix, err := in.ReadSlice('\n')
		if len(prefix) > 0 && (err == nil || errors.Is(err, io.EOF) || errors.Is(err, bufio.ErrBufferFull)) {
			more, stop := handle(bytes.TrimRight(prefix, "\r\n"), number)
			if stop != nil || !more {
				return stop
			}
		}
		for errors.Is(err, bufio.ErrBufferFull) {
			_, err = in.ReadSlice('\n')
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func readFASTA(in io.Reader) (System, error) {
	collector := identity.NewCollector()
	if _, err := io.Copy(collector, in); err != nil {
		return System{}, err
	}
	collection, err := collector.Collection()
	if err != nil {
		return System{}, invalid("the fasta has no coordinate system: %v", err)
	}
	b := newBuilder(format.ContentFasta)
	for i, name := range collection.Names {
		if err := b.declare([]byte(name), collection.Lengths[i]); err != nil {
			return System{}, err
		}
	}
	return b.system, nil
}

func readGTF(in *bufio.Reader) (System, error) {
	b := newBuilder(format.ContentGTF)
	err := eachLine(in, func(line []byte, number int64) (bool, error) {
		if bytes.Equal(line, []byte("##FASTA")) || (len(line) > 0 && line[0] == '>') {
			return false, nil
		}
		if len(line) == 0 || line[0] == '#' {
			return true, nil
		}
		if n := bytes.Count(line, []byte{'\t'}) + 1; n != gtfColumns {
			return false, invalid("line %d of the gtf has %d tab-separated fields, want %d", number, n, gtfColumns)
		}
		_, err := b.add(line[:bytes.IndexByte(line, '\t')], UnknownLength)
		return true, err
	})
	return b.system, err
}

func readBED(in *bufio.Reader) (System, error) {
	b := newBuilder(FormatBED)
	err := eachLine(in, func(line []byte, number int64) (bool, error) {
		columns := bytes.Fields(line)
		if len(columns) == 0 || line[0] == '#' || string(columns[0]) == "track" || string(columns[0]) == "browser" {
			return true, nil
		}
		if len(columns) < minBEDColumns {
			return false, invalid("line %d of the bed has %d fields, want at least %d", number, len(columns), minBEDColumns)
		}
		start, startErr := position(columns[1])
		end, endErr := position(columns[2])
		if startErr != nil || endErr != nil || start > end {
			return false, invalid("line %d of the bed has no start and end", number)
		}
		_, err := b.add(columns[0], UnknownLength)
		return true, err
	})
	return b.system, err
}

func position(text []byte) (int64, error) {
	n, err := strconv.ParseInt(string(text), 10, 64)
	if err == nil && n < 0 {
		return 0, strconv.ErrRange
	}
	return n, err
}

func readIndex(in *bufio.Reader) (System, error) {
	b := newBuilder(FormatIndex)
	err := eachLine(in, func(line []byte, number int64) (bool, error) {
		columns := bytes.Split(line, []byte{'\t'})
		if len(columns) < minIndexColumns {
			return false, invalid("line %d of the fai has %d tab-separated fields, want at least %d", number, len(columns), minIndexColumns)
		}
		length, err := position(columns[1])
		if err != nil {
			return false, invalid("line %d of the fai has no length", number)
		}
		return true, b.declare(columns[0], length)
	})
	return b.system, err
}

func readVCF(in *bufio.Reader) (System, error) {
	declared, observed := newBuilder(FormatVCF), newBuilder(FormatVCF)
	header := true
	err := eachLine(in, func(line []byte, number int64) (bool, error) {
		switch {
		case header && bytes.HasPrefix(line, []byte("##contig=<")):
			name, length, err := contigOf(line)
			if err != nil {
				return false, invalid("line %d of the vcf: %v", number, err)
			}
			repeated, err := declared.add(name, length)
			if repeated && declared.seen[string(name)] != length {
				return false, invalid("the header of the vcf gives two lengths to %q", name)
			}
			return true, err
		case header && bytes.HasPrefix(line, []byte("##")):
			return true, nil
		case header && bytes.HasPrefix(line, []byte("#CHROM\t")):
			header = false
			return len(declared.seen) == 0, nil
		case header:
			return false, invalid("line %d of the vcf comes before its #CHROM line", number)
		case len(line) == 0:
			return true, nil
		}
		name, _, found := bytes.Cut(line, []byte{'\t'})
		if !found {
			return false, invalid("line %d of the vcf is not a record", number)
		}
		_, err := observed.add(name, UnknownLength)
		return true, err
	})
	switch {
	case err != nil:
		return System{}, err
	case header:
		return System{}, invalid("the vcf has no #CHROM line")
	case len(declared.seen) == 0:
		return observed.system, nil
	}
	declared.system.HeaderOnly = true
	return declared.system, nil
}

func contigOf(line []byte) (name []byte, length int64, err error) {
	rest := bytes.TrimPrefix(line, []byte("##contig=<"))
	length = UnknownLength
	for len(rest) > 0 && rest[0] != '>' {
		field, value, found := bytes.Cut(rest, []byte{'='})
		if !found {
			return nil, 0, errors.New("a contig is not a list of key=value")
		}
		end := bytes.IndexAny(value, ",>")
		if len(value) > 0 && value[0] == '"' {
			if end = closingQuote(value); end >= 0 {
				end++
			}
		}
		if end < 0 {
			return nil, 0, errors.New("a contig has no closing >")
		}
		switch string(field) {
		case "ID":
			name = value[:end]
		case "length":
			if length, err = position(value[:end]); err != nil {
				return nil, 0, errors.New("the length of a contig is not a number")
			}
		}
		rest = bytes.TrimPrefix(value[end:], []byte{','})
	}
	if len(rest) == 0 {
		return nil, 0, errors.New("a contig has no closing >")
	}
	return name, length, nil
}

func closingQuote(value []byte) int {
	for i := 1; i < len(value); i++ {
		switch value[i] {
		case '\\':
			i++
		case '"':
			return i
		}
	}
	return -1
}

func readBAM(in *bufio.Reader) (System, error) {
	if _, err := in.Discard(bamMagicSize); err != nil {
		return System{}, err
	}
	text, err := size(in, "header text")
	if err != nil {
		return System{}, err
	}
	if _, err := io.CopyN(io.Discard, in, text); err != nil {
		return System{}, unexpected(err)
	}
	count, err := size(in, "number of sequences")
	if err != nil {
		return System{}, err
	}
	b := newBuilder(format.ContentBAM)
	b.system.HeaderOnly = true
	for range count {
		width, err := size(in, "length of a name")
		if err != nil {
			return System{}, err
		}
		if width < 1 || width > maxLabelBytes {
			return System{}, invalid("the header of the bam has a name of %d bytes", width)
		}
		name := make([]byte, width)
		if _, err := io.ReadFull(in, name); err != nil {
			return System{}, unexpected(err)
		}
		if bytes.IndexByte(name, 0) != len(name)-1 {
			return System{}, invalid("a name in the header of the bam does not end where it should")
		}
		length, err := size(in, "length of a sequence")
		if err != nil {
			return System{}, err
		}
		if err := b.declare(name[:len(name)-1], length); err != nil {
			return System{}, err
		}
	}
	return b.system, nil
}

func size(in io.Reader, what string) (int64, error) {
	var raw [4]byte
	if _, err := io.ReadFull(in, raw[:]); err != nil {
		return 0, unexpected(err)
	}
	n := int32(binary.LittleEndian.Uint32(raw[:]))
	if n < 0 {
		return 0, invalid("the header of the bam has a negative %s", what)
	}
	return int64(n), nil
}

func unexpected(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}
