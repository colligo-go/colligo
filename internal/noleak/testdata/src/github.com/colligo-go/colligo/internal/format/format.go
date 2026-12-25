package format

import (
	"strings"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/secret"
)

func compressed(n secret.Name) bool { return strings.HasSuffix(fsaccess.Reveal(n.Raw), ".gz") }
