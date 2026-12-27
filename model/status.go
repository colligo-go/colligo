package model

// Status is the custody state of a file: one of the states of SPEC §4.
type Status string

// Only StatusDone counts towards what a source declared. A StatusStale file changed
// on the disk after it was verified, a StatusSuperseded one was replaced at its
// source, and the attempts of a StatusAbandoned one ran out.
const (
	StatusPending     Status = "pending"
	StatusQueued      Status = "queued"
	StatusDownloading Status = "downloading"
	StatusVerifying   Status = "verifying"
	StatusValidating  Status = "validating"
	StatusDone        Status = "done"
	StatusFailed      Status = "failed"
	StatusRetrying    Status = "retrying"
	StatusAbandoned   Status = "abandoned"
	StatusInvalid     Status = "invalid"
	StatusStale       Status = "stale"
	StatusSuperseded  Status = "superseded"
	StatusAdopted     Status = "adopted"
)

var transitions = map[Status][]Status{
	StatusPending:     {StatusQueued, StatusAdopted},
	StatusQueued:      {StatusDownloading},
	StatusDownloading: {StatusVerifying, StatusFailed, StatusSuperseded},
	StatusVerifying:   {StatusValidating, StatusFailed},
	StatusValidating:  {StatusDone, StatusInvalid},
	StatusFailed:      {StatusRetrying, StatusAbandoned},
	StatusRetrying:    {StatusDownloading},
	StatusAbandoned:   {StatusRetrying},
	StatusDone:        {StatusStale, StatusSuperseded},
	StatusStale:       {StatusVerifying},
	StatusInvalid:     {StatusVerifying},
	StatusAdopted:     {StatusVerifying, StatusStale},
}

// CanTransition reports whether the table of SPEC §4 allows an event from
// one status to the other. The table is the one spec/resume.tla checks.
func CanTransition(from, to Status) bool {
	for _, allowed := range transitions[from] {
		if allowed == to {
			return true
		}
	}
	return false
}

// Statuses returns every state that a file can be in.
func Statuses() []Status {
	return []Status{
		StatusPending, StatusQueued, StatusDownloading, StatusVerifying, StatusValidating, StatusDone,
		StatusFailed, StatusRetrying, StatusAbandoned, StatusInvalid, StatusStale, StatusSuperseded, StatusAdopted,
	}
}
