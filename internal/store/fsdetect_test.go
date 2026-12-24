package store

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestClassifyLinux(t *testing.T) {
	cases := []struct {
		magic uint32
		want  Filesystem
	}{
		{0xEF53, Filesystem{Type: "ext4", Local: true}},
		{0x58465342, Filesystem{Type: "xfs", Local: true}},
		{0x9123683E, Filesystem{Type: "btrfs", Local: true}},
		{0x2FC12FC1, Filesystem{Type: "zfs", Local: true}},
		{0xF2F52010, Filesystem{Type: "f2fs", Local: true}},
		{0xCA451A4E, Filesystem{Type: "bcachefs", Local: true}},
		{0x01021994, Filesystem{Type: "tmpfs", Local: true}},
		{0x794C7630, Filesystem{Type: "overlay", Local: true}},
		{0x6969, Filesystem{Type: "nfs"}},
		{0x517B, Filesystem{Type: "smb"}},
		{0xFF534D42, Filesystem{Type: "cifs"}},
		{0xFE534D42, Filesystem{Type: "smb2"}},
		{0x0BD00BD0, Filesystem{Type: "lustre"}},
		{0x47504653, Filesystem{Type: "gpfs"}},
		{0x00C36400, Filesystem{Type: "ceph"}},
		{0x19830326, Filesystem{Type: "beegfs"}},
		{0x65735546, Filesystem{Type: "fuse"}},
		{0x5346414F, Filesystem{Type: "afs"}},
		{0x6B414653, Filesystem{Type: "afs"}},
		{0x01021997, Filesystem{Type: "9p"}},
		{0x2BAD1DEA, Filesystem{Type: "0x2bad1dea"}},
	}
	for _, c := range cases {
		if got := classifyLinux(c.magic); got != c.want {
			t.Errorf("%#x is %+v, want %+v", c.magic, got, c.want)
		}
	}
}

func TestClassifyDarwin(t *testing.T) {
	for kind, local := range map[string]bool{"apfs": true, "hfs": true, "nfs": false, "smbfs": false, "macfuse": false, "exfat": false, "": false} {
		if got := classifyDarwin(kind); got != (Filesystem{Type: kind, Local: local}) {
			t.Errorf("%q is %+v, want Local %v", kind, got, local)
		}
	}
}

func TestLocalFilesystemsAreThoseOfTheContract(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "CONTRACT.md"))
	if err != nil {
		t.Fatal(err)
	}
	listed := func(system, kind string) []string {
		row := regexp.MustCompile(`(?m)^ *\| ` + system + ` \|[^|]*\|(.*)\|$`).FindStringSubmatch(string(raw))
		if row == nil {
			t.Fatalf("CONTRACT.md §2 has no row for %s", system)
		}
		kinds := regexp.MustCompile("`"+kind+"`").FindAllString(row[1], -1)
		for i := range kinds {
			kinds[i] = strings.Trim(kinds[i], "`")
		}
		return kinds
	}

	var inContract, inCode []uint32
	for _, text := range listed("Linux", "0x[0-9A-F]+") {
		magic, err := strconv.ParseUint(text, 0, 32)
		if err != nil {
			t.Fatal(err)
		}
		inContract = append(inContract, uint32(magic))
	}
	for magic, fs := range linuxFilesystems {
		if fs.Local {
			inCode = append(inCode, magic)
		}
	}
	slices.Sort(inContract)
	slices.Sort(inCode)
	if !slices.Equal(inCode, inContract) {
		t.Errorf("local filesystems of Linux in the code %#x\nin the contract %#x", inCode, inContract)
	}

	darwin := listed("macOS", "[a-z]+")
	if len(darwin) == 0 {
		t.Error("the contract lists no local filesystem of macOS")
	}
	for _, kind := range darwin {
		if !classifyDarwin(kind).Local {
			t.Errorf("%s is local in the contract and not in the code", kind)
		}
	}
}

func TestTheDirectoryOfTheTestIsLocal(t *testing.T) {
	fs, err := detectFilesystem(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if fs.Type == "" || !fs.Local {
		t.Fatalf("the temporary directory is on %+v, want a local filesystem with a name", fs)
	}
}
