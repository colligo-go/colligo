//go:build unix

package fsaccess

import "syscall"

const noFollow = syscall.O_NOFOLLOW
