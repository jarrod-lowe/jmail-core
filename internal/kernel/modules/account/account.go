// Package account is the module that knows how an account likes things: "Account" in MODULES.md describes it. Every account is
// the same so far, and this is the only place that says how. "When a day starts" in ORGANISING.md says why.
package account

import "github.com/jarrod-lowe/jmail-core/internal/kernel/modules/manifest"

// How every account is.
const (
	TimeZone    = "Pacific/Auckland" // as the IANA database names it
	DayStartsAt = 7                  // the hour there
	timeZone    = "timeZone"
	dayStartsAt = "dayStartsAt"
)

// Manifest is what the module says of itself.
var Manifest = manifest.Manifest{
	Module: "account", ContractVersion: manifest.Version, Version: 1,
	Variables: []manifest.Variable{
		{Key: timeZone, Type: manifest.Type{Kind: manifest.Text}},
		{Key: dayStartsAt, Type: manifest.Type{Kind: manifest.Number}},
	},
}

// Read gives all of it.
func Read(map[string]any) map[string]any {
	return map[string]any{timeZone: TimeZone, dayStartsAt: float64(DayStartsAt)}
}
