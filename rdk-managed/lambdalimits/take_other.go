//go:build !linux

package lambdalimits

import "errors"

// Lambda is Linux. This is here so that the package compiles where people run its tests.
func receive(string) ([]byte, error) {
	return nil, errors.New("this works only on Linux, as in Lambda")
}
