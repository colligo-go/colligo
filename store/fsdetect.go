package store

import "fmt"

// Filesystem is what statfs says about the directory of the database.
// Known is false where the system cannot tell, which is handled as a
// network filesystem: DELETE works on any filesystem, WAL corrupts in
// silence on a network one.
type Filesystem struct {
	Type    string
	Network bool
	Known   bool
}

var linuxNetworkFilesystems = map[uint32]string{
	0x6969:     "nfs",
	0x517B:     "smb",
	0xFF534D42: "cifs",
	0xFE534D42: "smb2",
	0x0BD00BD0: "lustre",
	0x47504653: "gpfs",
	0x65735546: "fuse",
	0x5346414F: "afs",
	0x6B414653: "afs",
	0x01021997: "9p",
}

func classifyLinux(magic uint32) Filesystem {
	if kind, ok := linuxNetworkFilesystems[magic]; ok {
		return Filesystem{Type: kind, Network: true, Known: true}
	}
	return Filesystem{Type: fmt.Sprintf("0x%x", magic), Known: true}
}
