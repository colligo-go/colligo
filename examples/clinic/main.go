// Command clinic is an example of colligo with a source of its own, a clinic
// that does not exist, to copy to another module (docs/CONTRIBUTING.md, "Adapter
// for a private source").
package main

import (
	"os"

	"github.com/colligo-go/colligo/cmd/colligo/study"
)

func main() {
	os.Exit(study.Run(os.Args[1:], os.Stdout, os.Stderr, Clinic(os.Getenv("CLINIC_HOST"))))
}
