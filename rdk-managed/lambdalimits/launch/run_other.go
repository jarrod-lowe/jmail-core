//go:build !linux

package launch

import "errors"

// Lambda is Linux. This is here so that the package compiles where people run its tests.
func run(string, []byte, []string) error { return errors.New("this works only on Linux, as in Lambda") }
