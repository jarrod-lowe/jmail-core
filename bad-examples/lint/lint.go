// Package lint is a deliberately bad example: it compiles and is formatted, but it
// compares an error with ==, which misses a wrapped one. The linter errorlint finds that.
package lint

import "io"

// AtEnd says whether err is the end of the input.
func AtEnd(err error) bool {
	return err == io.EOF
}
