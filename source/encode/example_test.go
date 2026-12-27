package encode_test

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/colligo-go/colligo/source/encode"
	"github.com/colligo-go/colligo/sourcetest"
)

func ExampleSource_Fetch() {
	answer, err := os.ReadFile("testdata/ENCSR000AIZ.json")
	if err != nil {
		log.Fatal(err)
	}
	net := &sourcetest.Recorder{Body: answer, ContentType: "application/json"}
	fetched, err := encode.New(encode.WithTransport(net)).Fetch(context.Background(), "ENCSR000AIZ")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(len(fetched.Samples), "runs")
	for _, run := range fetched.SetAside {
		fmt.Println(run.Accession, run.SourceStatus)
	}
	// Output:
	// 10 runs
	// ENCFF002EXH revoked
	// ENCFF002EXK revoked
}
