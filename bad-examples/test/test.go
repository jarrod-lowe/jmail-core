// Package test is a deliberately bad example: its unit test fails.
package test

// Add should return the sum of a and b, and does not.
func Add(a, b int) int {
	return a - b
}
