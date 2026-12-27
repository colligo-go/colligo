package ensembl_test

import (
	"fmt"

	"github.com/colligo-go/colligo/source/ensembl"
)

func ExampleParseRelease() {
	release, ok := ensembl.ParseRelease("homo_sapiens-116")
	fmt.Println(release.Species, release.Label(), ok)
	// Output: homo_sapiens Ensembl 116 true
}
