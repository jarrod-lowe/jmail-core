// Package times is the module that works out a moment from another: "Times" in MODULES.md describes it. It knows all that there
// is to know of days, hours and time zones, so that a moment is all that anything else has to do with.
package times

import (
	"math"
	"time"
	_ "time/tzdata" // Lambda may not have the time zones

	"github.com/jarrod-lowe/jmail-core/internal/kernel/modules/manifest"
)

// The names of what it takes and gives.
const (
	from, timeZone, plusDays, plusHours, atHour = "from", "timeZone", "plusDays", "plusHours", "atHour"

	gives = "time"
)

// most is the most days or hours that can be added, or taken off.
const most = 100_000

// Manifest is what the module says of itself.
var Manifest = manifest.Manifest{
	Module: "times", ContractVersion: manifest.Version, Version: 1,
	Args: []manifest.Arg{
		{Key: from, Type: manifest.Type{Kind: manifest.Moment}, Needed: true},
		{Key: timeZone, Type: manifest.Type{Kind: manifest.Text}, Needed: true},
		{Key: plusDays, Type: manifest.Type{Kind: manifest.Number}},
		{Key: plusHours, Type: manifest.Type{Kind: manifest.Number}},
		{Key: atHour, Type: manifest.Type{Kind: manifest.Number}},
	},
	Variables: []manifest.Variable{{Key: gives, Type: manifest.Type{Kind: manifest.Moment}}},
}

// Read adds the days, as the calendar of the time zone counts them, and then the hours. Then it goes to the start of the hour
// that is asked for, on the day that it is there. If anything isn't as it should be, it gives nothing.
func Read(args map[string]any) map[string]any {
	at, isMoment := args[from].(time.Time)
	zone, _ := args[timeZone].(string)
	if !isMoment || zone == "" || zone == "Local" { // Go has a meaning for these two
		return nil
	}
	there, err := time.LoadLocation(zone)
	if err != nil {
		return nil
	}
	days, ok1 := whole(args, plusDays, -most, most)
	hours, ok2 := whole(args, plusHours, -most, most)
	hour, ok3 := whole(args, atHour, 0, 23)
	if !ok1 || !ok2 || !ok3 {
		return nil
	}
	at = at.In(there)
	if days != 0 { // or a time that the clock has twice could become the other one
		at = at.AddDate(0, 0, days)
	}
	at = at.Add(time.Duration(hours) * time.Hour)
	if args[atHour] != nil {
		year, month, day := at.Date()
		at = time.Date(year, month, day, hour, 0, 0, 0, there)
	}
	return map[string]any{gives: at.UTC()}
}

// whole gives a whole number from least to greatest, or 0 if there is none. It isn't ok if there is anything else.
func whole(args map[string]any, name string, least, greatest int) (int, bool) {
	if args[name] == nil {
		return 0, true
	}
	n, ok := args[name].(float64)
	if !ok || n != math.Trunc(n) || n < float64(least) || n > float64(greatest) { // NaN isn't the same as itself
		return 0, false
	}
	return int(n), true
}
