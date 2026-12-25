//go:build !(darwin || dragonfly || freebsd || linux || netbsd || openbsd)

package fsaccess

import (
	"errors"
	"os"
)

func lockFile(string, os.FileMode) (*os.File, error) { return nil, errors.ErrUnsupported }

func lockHeld(string) (bool, error) { return false, errors.ErrUnsupported }
