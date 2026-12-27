package logf_test

import (
	"fmt"

	"github.com/colligo-go/colligo/logf"
	"github.com/colligo-go/colligo/secret"
)

func ExampleField() {
	file := secret.RestrictedName("/data/patient-0042.bam", "file-7")
	fmt.Println(logf.Name("file", file), logf.Int("reads", 22935521))
	// Output: file=file-7 reads=22935521
}
