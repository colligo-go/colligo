package format

import "encoding/binary"

var (
	notABase    = allExcept([]byte("ACGTUNRYSWKMBDHVacgtunryswkmbdhv.0123"))
	notAQuality = allExcept(qualities())
)

func allExcept(allowed []byte) (marked [256]bool) {
	for i := range marked {
		marked[i] = true
	}
	for _, c := range allowed {
		marked[c] = false
	}
	return marked
}

func qualities() []byte {
	var out []byte
	for c := byte('!'); c <= '~'; c++ {
		out = append(out, c)
	}
	return out
}

func indexMarked(part []byte, marked *[256]bool) int {
	for i, c := range part {
		if marked[c] {
			return i
		}
	}
	return -1
}

const (
	eachByte = 0x0101010101010101
	topBits  = 0x80 * eachByte
	lowBits  = 0x7f * eachByte
)

func indexNotABase(part []byte) int {
	at := 0
	for ; at+8 <= len(part); at += 8 {
		w := binary.LittleEndian.Uint64(part[at:])
		if (w|(differs(w, 'A')&differs(w, 'C')&differs(w, 'G')&differs(w, 'T')&differs(w, 'N')))&topBits == 0 {
			continue
		}
		if i := indexMarked(part[at:at+8], &notABase); i >= 0 {
			return at + i
		}
	}
	if i := indexMarked(part[at:], &notABase); i >= 0 {
		return at + i
	}
	return -1
}

func differs(w uint64, base byte) uint64 { return (w ^ uint64(base)*eachByte) + lowBits }

func indexNotAQuality(part []byte) int {
	at := 0
	for ; at+8 <= len(part); at += 8 {
		w := binary.LittleEndian.Uint64(part[at:])
		if below, above := (w-'!'*eachByte)&^w, (w+eachByte)|w; (below|above)&topBits != 0 {
			return at + indexMarked(part[at:at+8], &notAQuality)
		}
	}
	if i := indexMarked(part[at:], &notAQuality); i >= 0 {
		return at + i
	}
	return -1
}
