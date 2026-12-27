package secret_test

import (
	"fmt"
	"log"

	"github.com/colligo-go/colligo/secret"
)

func ExampleEndpoint() {
	address, err := secret.NewEndpoint("https://example.org/reads/SRR1039508_1.fastq.gz?token=hunter2")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(address)
	fmt.Println(address.Host(), address.Base(), address.HasQuery())
	fmt.Println(address.Restrict())
	// Output:
	// https://example.org/reads/SRR1039508_1.fastq.gz
	// example.org SRR1039508_1.fastq.gz true
	// https://example.org/[REDACTED]
}

func ExampleRestrictedName() {
	file := secret.RestrictedName("/data/patient-0042.bam", "file-7")
	fmt.Println(file)
	fmt.Println(file.WithSuffix(".part"))
	// Output:
	// file-7
	// file-7.part
}

func ExampleSecret() {
	key := secret.NewSecret("hunter2")
	fmt.Printf("%v %#v\n", key, struct{ Key secret.Secret }{key})
	// Output: [REDACTED] struct { Key secret.Secret }{Key:[REDACTED]}
}
