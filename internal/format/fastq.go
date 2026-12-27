package format

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"hash"

	"lukechampine.com/blake3"

	"github.com/colligo-go/colligo/model"
)

var newline = []byte{'\n'}

const (
	maxLengthBuckets = 4096
	orderBufferSize  = 8 << 10
	orderSize        = 32
)

// ComparedReads is how many sequences, from the first, read_ends.reads covers.
const ComparedReads = 1000

type fastqValidator struct{}

func (fastqValidator) Format() string      { return ContentFastq }
func (fastqValidator) Version() string     { return "fastq-6" }
func (fastqValidator) MagicPrefix() []byte { return []byte{'@'} }
func (fastqValidator) Compressed() bool    { return false }
func (v fastqValidator) NewExtractor() Extractor {
	return rejectBOM(ContentFastq, v.Version(), newFastqExtractor())
}

type fastqExtractor struct {
	lines    lineReader
	state    uint8
	seqLen   int
	records  int64
	bases    int64
	lengths  map[int]int64
	overflow int64
	alike    int64
	alikeLen int
	first    []byte
	last     []byte
	hasID    bool
	blank    int64
	blankAt  int64
	bad      *problem
	order    hash.Hash
	pending  []byte
	mate     int
	reads    hash.Hash
	called   bool
	barcode  barcodeValue
	returnAt int64
}

func newFastqExtractor() *fastqExtractor {
	f := &fastqExtractor{
		lengths: make(map[int]int64),
		order:   blake3.New(orderSize, nil),
		pending: make([]byte, 0, orderBufferSize),
		reads:   blake3.New(orderSize, nil),
	}
	f.lines.scan = f.letters
	f.lines.handle = f.line
	return f
}

func (f *fastqExtractor) Write(p []byte) (int, error) {
	for rest := p; len(rest) > 0 && f.bad == nil; {
		if f.state == 0 && f.blank == 0 && !f.lines.unfinished() {
			plain := f.plainRecords(rest)
			f.lines.pos += int64(plain)
			rest = rest[plain:]
		}
		rest = f.lines.next(rest)
	}
	return len(p), nil
}

func (f *fastqExtractor) plainRecords(p []byte) (size int) {
	for {
		header, rest, whole := bytes.Cut(p[size:], newline)
		if !whole || len(header) == 0 || len(header) > maxKeptLine || header[0] != '@' || header[len(header)-1] == '\r' {
			return size
		}
		length := lineLength(rest, f.seqLen)
		if length < 0 || indexNotABase(rest[:length]) >= 0 {
			return size
		}
		sequence, rest := rest[:length], rest[length+1:]
		if len(rest) == 0 || rest[0] != '+' {
			return size
		}
		separator := lineLength(rest, 1)
		if separator < 0 {
			return size
		}
		rest = rest[separator+1:]
		if length >= len(rest) || rest[length] != '\n' || indexNotAQuality(rest[:length]) >= 0 {
			return size
		}
		f.recordID(header[1:])
		f.sequence(sequence[:min(length, maxKeptLine)])
		f.seqLen = length
		f.count(length)
		size += len(header) + separator + 2*length + 4
	}
}

func lineLength(p []byte, likely int) int {
	if likely < len(p) && p[likely] == '\n' {
		return likely
	}
	return bytes.IndexByte(p, '\n')
}

func (f *fastqExtractor) fail(reason string, offset int64) {
	f.bad = &problem{reason: reason, offset: offset}
}

func (f *fastqExtractor) letters(part []byte, offset int64) {
	if f.bad != nil || (f.state != 1 && f.state != 3) {
		return
	}
	strange, label := indexNotABase, "sequence"
	if f.state == 3 {
		strange, label = indexNotAQuality, "quality"
	}
	if f.returnAt > 0 {
		f.fail(fmt.Sprintf("the %s line holds %q", label, '\r'), f.returnAt)
		return
	}
	if last := len(part) - 1; part[last] == '\r' {
		f.returnAt = offset + int64(last)
		part = part[:last]
	}
	if at := strange(part); at >= 0 {
		f.fail(fmt.Sprintf("the %s line holds %q", label, part[at]), offset+int64(at))
	}
}

func (f *fastqExtractor) line(line []byte, length int, offset int64) {
	f.returnAt = 0
	if f.bad != nil {
		return
	}
	switch f.state {
	case 0:
		if length == 0 {
			if f.blank == 0 {
				f.blankAt = offset
			}
			f.blank++
			return
		}
		if f.blank > 0 {
			f.fail("blank line inside the file", f.blankAt)
			return
		}
		if line[0] != '@' {
			f.fail("record does not start with '@'", offset)
			return
		}
		f.recordID(line[1:])
		f.state = 1
	case 1:
		f.seqLen = length
		f.sequence(line)
		f.state = 2
	case 2:
		if length == 0 || line[0] != '+' {
			f.fail("separator line does not start with '+'", offset)
			return
		}
		f.state = 3
	default:
		if length != f.seqLen {
			f.fail(fmt.Sprintf("quality length %d differs from sequence length %d", length, f.seqLen), offset)
			return
		}
		f.count(length)
		f.state = 0
	}
}

func (f *fastqExtractor) sequence(line []byte) {
	if f.records < ComparedReads {
		f.reads.Write(line)
		f.reads.Write(newline)
		f.called = f.called || len(bytes.Trim(line, "Nn.")) > 0
	}
	f.barcode.count(line)
}

func (f *fastqExtractor) count(length int) {
	f.records++
	f.bases += int64(length)
	if length != f.alikeLen {
		f.countAlike()
		f.alikeLen = length
	}
	f.alike++
}

func (f *fastqExtractor) countAlike() {
	if f.alike == 0 {
		return
	}
	if _, seen := f.lengths[f.alikeLen]; seen || len(f.lengths) < maxLengthBuckets {
		f.lengths[f.alikeLen] += f.alike
	} else {
		f.overflow += f.alike
	}
	f.alike = 0
}

func (f *fastqExtractor) recordID(header []byte) {
	end := len(header)
	for i, c := range header {
		if c == ' ' || c == '\t' {
			end = i
			break
		}
	}
	id := header[:end]
	if n := len(id); n > 0 && id[n-1] == '\r' {
		id = id[:n-1]
	}
	mate := mateOf(id, header)
	id = stripMateSuffix(id)
	if !f.hasID {
		f.first = append(f.first[:0], id...)
		f.hasID = true
		f.mate = mate
	}
	if mate != f.mate {
		f.mate = 0
	}
	f.last = append(f.last[:0], id...)
	f.addToOrder(id)
}

func (f *fastqExtractor) addToOrder(id []byte) {
	if len(f.pending)+len(id)+1 > cap(f.pending) {
		f.order.Write(f.pending)
		f.pending = f.pending[:0]
	}
	if len(id)+1 > cap(f.pending) {
		f.order.Write(id)
		f.order.Write(newline)
		return
	}
	f.pending = append(f.pending, id...)
	f.pending = append(f.pending, '\n')
}

func (f *fastqExtractor) orderDigest() string {
	f.order.Write(f.pending)
	f.pending = f.pending[:0]
	return hex.EncodeToString(f.order.Sum(nil))
}

type recordsValue struct {
	Records  int64         `json:"records"`
	Bases    int64         `json:"bases"`
	Lengths  map[int]int64 `json:"length_histogram"`
	Overflow int64         `json:"length_overflow"`
}

type readEndsValue struct {
	First string `json:"first"`
	Last  string `json:"last"`
	Mate  int    `json:"mate"`
	Reads string `json:"reads"`
}

type readOrderValue struct {
	BLAKE3 string `json:"blake3"`
}

func (f *fastqExtractor) Finish() ([]model.Fact, error) {
	noFinalNewline := f.bad == nil && f.lines.unfinished()
	if noFinalNewline {
		if f.state == 3 && f.lines.lengthWithoutBreak() == f.seqLen {
			f.lines.finish()
		} else {
			f.fail("last line is incomplete", f.lines.pos)
		}
	}
	if f.bad == nil {
		switch {
		case f.state != 0:
			f.fail("line count is not a multiple of 4", f.lines.pos)
		case f.records == 0:
			f.fail("no records", 0)
		}
	}
	version := fastqValidator{}.Version()
	sv := structureValue{Format: ContentFastq, Valid: f.bad == nil, TrailingBlankLines: f.blank, NoFinalNewline: noFinalNewline && f.bad == nil}
	if f.bad != nil {
		sv.Reason, sv.Offset, sv.TrailingBlankLines = f.bad.reason, f.bad.offset, 0
	}
	structure, err := model.NewFact("structure", version, sv)
	if err != nil || f.bad != nil {
		return []model.Fact{structure}, err
	}
	f.countAlike()
	records, err := model.NewFact("records", version, recordsValue{Records: f.records, Bases: f.bases, Lengths: f.lengths, Overflow: f.overflow})
	if err != nil {
		return nil, err
	}
	ev := readEndsValue{First: string(f.first), Last: string(f.last), Mate: f.mate}
	if f.called {
		ev.Reads = hex.EncodeToString(f.reads.Sum(nil))
	}
	ends, err := model.NewFact("read_ends", version, ev)
	if err != nil {
		return nil, err
	}
	order, err := model.NewFact("read_order", version, readOrderValue{BLAKE3: f.orderDigest()})
	if err != nil {
		return nil, err
	}
	barcode, err := model.NewFact("barcode", barcodeVersion, f.barcode)
	if err != nil {
		return nil, err
	}
	return []model.Fact{structure, records, ends, order, barcode}, nil
}

// EndsOnFastqRecord reports whether the end of a FASTQ closes a record: its
// last line, the quality, is as long as the sequence two lines above.
func EndsOnFastqRecord(tail []byte) bool {
	lines := bytes.Split(tail, newline)
	if len(lines) < 4 {
		return false
	}
	last := lines[len(lines)-4:]
	sequence, quality := bytes.TrimSuffix(last[1], []byte{'\r'}), bytes.TrimSuffix(last[3], []byte{'\r'})
	return bytes.HasPrefix(last[0], []byte{'@'}) && bytes.HasPrefix(last[2], []byte{'+'}) && len(sequence) == len(quality)
}

func mateOf(id, header []byte) int {
	if len(stripMateSuffix(id)) < len(id) {
		return int(id[len(id)-1] - '0')
	}
	rest := header[min(len(header), len(id)+1):]
	if len(rest) >= 4 && (rest[0] == '1' || rest[0] == '2') && rest[1] == ':' && (rest[2] == 'Y' || rest[2] == 'N') && rest[3] == ':' {
		return int(rest[0] - '0')
	}
	if n := len(rest); n >= 3 && rest[n-2] == '/' && (rest[n-1] == '1' || rest[n-1] == '2') {
		return int(rest[n-1] - '0')
	}
	return 0
}

func stripMateSuffix(id []byte) []byte {
	n := len(id)
	if n < 2 || (id[n-1] != '1' && id[n-1] != '2') {
		return id
	}
	if id[n-2] == '/' || isReadIDsSuffix(id) {
		return id[:n-2]
	}
	return id
}

func isReadIDsSuffix(id []byte) bool {
	rest := id[:len(id)-2]
	if id[len(id)-2] != '.' {
		return false
	}
	spotStart := len(rest)
	for spotStart > 0 && isDigit(rest[spotStart-1]) {
		spotStart--
	}
	if spotStart == len(rest) || spotStart == 0 || rest[spotStart-1] != '.' {
		return false
	}
	accession := rest[:spotStart-1]
	if len(accession) < 4 || accession[1] != 'R' || accession[2] != 'R' {
		return false
	}
	if c := accession[0]; c != 'S' && c != 'E' && c != 'D' {
		return false
	}
	for _, c := range accession[3:] {
		if !isDigit(c) {
			return false
		}
	}
	return true
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }
