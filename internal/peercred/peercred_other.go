//go:build !darwin && !linux

package peercred

import "errors"

func peerPID(int) (int, error) { return 0, errors.ErrUnsupported }
