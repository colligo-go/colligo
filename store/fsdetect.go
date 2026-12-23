package store

import "fmt"

// Filesystem is what statfs says about the directory of the database.
// Local is true only for what CONTRACT.md §2 lists: DELETE works on any
// filesystem, WAL corrupts in silence on one that two machines share.
type Filesystem struct {
	Type  string
	Local bool
}

var linuxFilesystems = map[uint32]Filesystem{
	0xEF53:     {Type: "ext4", Local: true},
	0x58465342: {Type: "xfs", Local: true},
	0x9123683E: {Type: "btrfs", Local: true},
	0x2FC12FC1: {Type: "zfs", Local: true},
	0xF2F52010: {Type: "f2fs", Local: true},
	0xCA451A4E: {Type: "bcachefs", Local: true},
	0x01021994: {Type: "tmpfs", Local: true},
	0x794C7630: {Type: "overlay", Local: true},
	0x6969:     {Type: "nfs"},
	0x517B:     {Type: "smb"},
	0xFF534D42: {Type: "cifs"},
	0xFE534D42: {Type: "smb2"},
	0x0BD00BD0: {Type: "lustre"},
	0x47504653: {Type: "gpfs"},
	0x00C36400: {Type: "ceph"},
	0x19830326: {Type: "beegfs"},
	0x65735546: {Type: "fuse"},
	0x5346414F: {Type: "afs"},
	0x6B414653: {Type: "afs"},
	0x01021997: {Type: "9p"},
}

func classifyLinux(magic uint32) Filesystem {
	if fs, ok := linuxFilesystems[magic]; ok {
		return fs
	}
	return Filesystem{Type: fmt.Sprintf("0x%x", magic)}
}

func classifyDarwin(kind string) Filesystem {
	return Filesystem{Type: kind, Local: kind == "apfs" || kind == "hfs"}
}
