package listing

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/secret"
)

func TestALineThatCannotBeUsedIsAnIssueAndItsFileIsNotListed(t *testing.T) {
	list := List{Name: secret.NewName("CHECKSUMS"), Code: "checksums", Line: regexp.MustCompile(`^([0-9]{5}) +([0-9]+)[ \t]+(\S+)$`)}
	sums, issues := list.Read([]byte(strings.Join([]string{
		"49151 137815 a.gz\r",
		"",
		"00743  38422\tb.gz",
		"not a line",
		"00001 1 ../c.gz",
		"00001 1 ..",
		"00001 1 sub\\d.gz",
		"49151 137815 a.gz",
		"00002 2 e.gz",
		"00003 3 e.gz",
		"00002 2 e.gz",
	}, "\n")))
	if want := map[string]string{"a.gz": "49151 137815", "b.gz": "00743 38422"}; !maps.Equal(sums, want) {
		t.Errorf("sums %v, want %v", sums, want)
	}
	var got []string
	for _, issue := range issues {
		got = append(got, issue.Code+": "+issue.Message)
		if issue.Subject != "CHECKSUMS" || issue.Severity != "blocking" {
			t.Errorf("issue %+v", issue)
		}
	}
	if want := []string{
		"checksums_line_malformed: line 4 is not a checksum and the name of a file",
		"checksums_name_unsafe: line 5 names a file outside the folder",
		"checksums_name_unsafe: line 6 names a file outside the folder",
		"checksums_name_unsafe: line 7 names a file outside the folder",
		"checksums_name_repeated: line 10 lists e.gz again with another checksum",
	}; !slices.Equal(got, want) {
		t.Errorf("issues\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestALineLongerThanAnyIsAnIssueAndTheOnesBeforeItAreKept(t *testing.T) {
	list := List{Name: secret.NewName("MD5SUMS"), Code: "md5sums", Line: regexp.MustCompile(`^([0-9a-f]{32}) +(\S+)$`)}
	const sum = "0123456789abcdef0123456789abcdef"
	sums, issues := list.Read([]byte(sum + "  a.gz\n" + sum + "  " + strings.Repeat("b", 1<<17) + "\n"))
	if len(sums) != 1 || sums["a.gz"] != sum || len(issues) != 1 || issues[0].Code != "md5sums_line_malformed" || !strings.HasPrefix(issues[0].Message, "line 2: ") {
		t.Errorf("%d sums, issues %+v", len(sums), issues)
	}
}
