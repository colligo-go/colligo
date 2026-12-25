package format

const (
	barcodeVersion = "fastq-barcode-1"
	umi10End       = 26
	umi12End       = 28
)

type tail struct {
	Reads int64 `json:"reads"`
	T     int64 `json:"t"`
}

type barcodeValue struct {
	AfterUMI10 tail `json:"after_umi_10"`
	AfterUMI12 tail `json:"after_umi_12"`
}

func (b *barcodeValue) count(sequence []byte) {
	if len(sequence) < umi10End+2 {
		return
	}
	b.AfterUMI10.Reads++
	after10 := thymine(sequence[umi10End : umi10End+2])
	if after10 {
		b.AfterUMI10.T++
	}
	if len(sequence) < umi12End+3 {
		return
	}
	b.AfterUMI12.Reads++
	if !after10 && thymine(sequence[umi12End:umi12End+3]) {
		b.AfterUMI12.T++
	}
}

func thymine(bases []byte) bool {
	for _, b := range bases {
		if b|0x20 != 't' {
			return false
		}
	}
	return true
}
