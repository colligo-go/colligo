package names

import (
	"testing"

	"github.com/colligo-go/colligo/secret"
)

func TestShown(t *testing.T) {
	if n := secret.NewName("a"); n.String() != "a" {
		t.Error("a test says what a name prints")
	}
}
