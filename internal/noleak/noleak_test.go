package noleak

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"
)

func TestAnalyzer(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), Analyzer, module+"a", module+"debuglog", module+"transport", module+"internal/nottransport", module+"names", module+"internal/store", module+"secret",
		module+"internal/format", module+"internal/lockfile")
}
