package model

// Severity says what a finding does to the exit code of a command.
type Severity string

// A Fatal finding is exit 2: the file is not what was declared. A Blocking one is
// exit 3: something is missing or in doubt, and a person may accept it. An
// Advisory one is said, and leaves the exit code as it is.
const (
	Fatal    Severity = "fatal"
	Blocking Severity = "blocking"
	Advisory Severity = "advisory"
)

// Rank is higher for the graver severity, and 0 for one that does not exist.
func (s Severity) Rank() int {
	switch s {
	case Fatal:
		return 3
	case Blocking:
		return 2
	case Advisory:
		return 1
	}
	return 0
}
