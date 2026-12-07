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
	return heavy.Run(command, args, stdout, stderr), true
}
