package model_test

import (
	"errors"
	"fmt"

	"github.com/colligo-go/colligo/model"
)

func ExampleNotFoundError() {
	err := fmt.Errorf("fetch: %w", &model.NotFoundError{Source: "ena", Accession: "SRR0000001"})
	var absent *model.NotFoundError
	if errors.As(err, &absent) {
		fmt.Println(absent.Source, absent.Accession, absent.Severity())
	}
	// Output: ena SRR0000001 blocking
}

func ExampleCanTransition() {
	fmt.Println(model.CanTransition(model.StatusDone, model.StatusStale))
	fmt.Println(model.CanTransition(model.StatusFailed, model.StatusDone))
	// Output:
	// true
	// false
}
