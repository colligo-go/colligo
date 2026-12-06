//go:build !linux

package fsaccess

import "errors"

func spaceOf(string) (Space, error) { return Space{}, errors.ErrUnsupported }
