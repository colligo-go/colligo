package gencode_test

import (
	"fmt"

	"github.com/colligo-go/colligo/source/gencode"
)

func ExampleParseRelease() {
	release, ok := gencode.ParseRelease("vM33")
	fmt.Println(release.Label(), release.Organism(), ok)
	// Output: GENCODE M33 mouse true
}
