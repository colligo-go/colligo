package dfam_test

import (
	"fmt"

	"github.com/colligo-go/colligo/source/dfam"
)

func ExampleParseRelease() {
	release, ok := dfam.ParseRelease("Dfam 4.0-hmm")
	fmt.Println(release.Label(), release.Form, ok)
	// Output: Dfam 4.0 hmm true
}
