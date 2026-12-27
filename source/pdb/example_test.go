package pdb_test

import (
	"fmt"

	"github.com/colligo-go/colligo/source/pdb"
)

func ExampleParseEntry() {
	entry, ok := pdb.ParseEntry("pdb_00004hhb")
	fmt.Println(entry, ok)
	// Output: 4HHB true
}
