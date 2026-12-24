package downloader_test

import (
	"testing"

	"github.com/colligo-go/colligo/internal/downloader"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/journaltest"
	"github.com/colligo-go/colligo/secret"
)

func TestStateFilePassesTheJournalContract(t *testing.T) {
	journaltest.Run(t, func(t *testing.T) journaltest.Subject {
		mem := fsaccess.NewMem()
		name := downloader.StateFileFor(secret.NewName("/d/reads.fastq.gz"))
		return journaltest.Subject{
			Journal: downloader.NewStateFile(mem, name),
			Reopen:  func(*testing.T) downloader.Journal { return downloader.NewStateFile(mem, name) },
			PowerLoss: func(*testing.T) downloader.Journal {
				mem.PowerLoss()
				return downloader.NewStateFile(mem, name)
			},
		}
	})
}
