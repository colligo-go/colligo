package ena_test

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/colligo-go/colligo/source/ena"
	"github.com/colligo-go/colligo/sourcetest"
	"github.com/colligo-go/colligo/transport"
)

func Example() {
	net, err := transport.New(ena.New().Hosts())
	if err != nil {
		log.Fatal(err)
	}
	fetched, err := ena.New(ena.WithTransport(net)).Fetch(context.Background(), "SRP033351")
	if err != nil {
		log.Fatal(err)
	}
	for _, run := range fetched.Samples {
		fmt.Println(run.Accession, run.Layout, len(run.Artifacts))
	}
}

func ExampleSource_Fetch() {
	answer, err := os.ReadFile("testdata/DRR021374.tsv")
	if err != nil {
		log.Fatal(err)
	}
	net := &sourcetest.Recorder{Body: answer, ContentType: "text/tab-separated-values"}
	fetched, err := ena.New(ena.WithTransport(net)).Fetch(context.Background(), "DRR021374")
	if err != nil {
		log.Fatal(err)
	}
	for _, run := range fetched.Samples {
		fmt.Println(run.Accession, run.Layout, *run.Declared.ReadCount, "reads")
		for _, file := range run.Artifacts {
			fmt.Println(file.Name, file.Size, file.MD5)
		}
	}
	// Output:
	// DRR021374 PAIRED 13767 reads
	// DRR021374_1.fastq.gz 730247 8f8e57d7be5e2ad58b836563fe99457e
	// DRR021374_2.fastq.gz 935734 670182accbd67c947b86a2d4d8b3aef3
}
