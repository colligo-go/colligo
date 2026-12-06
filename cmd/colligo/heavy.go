package main

import (
	"io"
	"slices"

	"github.com/colligo-go/colligo/cmd/colligo/internal/heavy"
)

func runHeavy(command string, args []string, stdout, stderr io.Writer) (int, bool) {
	if !slices.Contains(heavy.Commands, command) {
		return 0, false
	}
	return heavy.Fetch(args, stdout, stderr, nil), true
}
