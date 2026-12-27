package transport_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/transport"
)

func ExampleNew() {
	client, err := transport.New([]string{"ebi.ac.uk"})
	if err != nil {
		log.Fatal(err)
	}
	elsewhere, err := secret.NewEndpoint("https://example.org/SRR1039508_1.fastq.gz")
	if err != nil {
		log.Fatal(err)
	}
	_, err = client.Get(context.Background(), elsewhere, nil)
	var foreign *transport.ForeignHostError
	if errors.As(err, &foreign) {
		fmt.Println("nothing was asked of", foreign.Host)
	}
	// Output: nothing was asked of example.org
}

func ExampleClient_Get() {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader("ACGTTGCA"))
	}))
	defer server.Close()

	client, err := transport.New([]string{"127.0.0.1"})
	if err != nil {
		log.Fatal(err)
	}
	file, err := secret.NewEndpoint(server.URL + "/reads.txt")
	if err != nil {
		log.Fatal(err)
	}
	rest, err := client.Get(context.Background(), file, &transport.ByteRange{Start: 4, End: -1})
	if err != nil {
		log.Fatal(err)
	}
	defer rest.Body.Close()
	bases, err := io.ReadAll(rest.Body)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%s, from byte %d of %d\n", bases, rest.Start, rest.Total)
	// Output: TGCA, from byte 4 of 8
}
