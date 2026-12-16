//go:build !darwin && !linux && !windows

package output

import "errors"

// Only the null device plays here until the system's output is written for
// this platform: openSystem and systemDevices are what it provides.

func openSystem(Options, int) (Device, error) {
	return nil, errors.New("output: no system audio output on this platform")
}

func systemDevices() ([]Info, error) {
	return nil, nil
}
