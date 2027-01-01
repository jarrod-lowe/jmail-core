package rows

import (
	"encoding/json"
	"math/big"
	"strconv"
	"strings"
)

// compare says which of two numbers is the larger, with all their digits: -1, 0 or 1.
func compare(a, b string) int {
	if a == b {
		return 0
	}
	return ratio(a).Cmp(ratio(b))
}

// maxExponent is more than DynamoDB's numbers and rdk apply's can have. One far beyond it would take
// a lot of memory.
const maxExponent = 1000

// isNumber reports whether s is a number as JSON writes one, which DynamoDB's are.
func isNumber(s string) bool {
	if s == "" || s[0] != '-' && (s[0] < '0' || s[0] > '9') || !json.Valid([]byte(s)) {
		return false
	}
	if _, exp, ok := strings.Cut(strings.ToLower(s), "e"); ok {
		n, err := strconv.Atoi(exp)
		return err == nil && -maxExponent <= n && n <= maxExponent
	}
	return true
}

func ratio(s string) *big.Rat {
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return new(big.Rat) // unreachable: UnmarshalJSON and rdk apply let only numbers in
	}
	return r
}
