package times

import (
	"maps"
	"math"
	"testing"
	"time"
)

func at(t *testing.T, moment string) time.Time {
	t.Helper()
	is, err := time.Parse(time.RFC3339, moment)
	if err != nil {
		t.Fatal(err)
	}
	return is
}

// In New Zealand the clocks go back on 4 April 2027, and forward on 26 September.
func TestRead(t *testing.T) {
	for name, c := range map[string]struct {
		from string
		args map[string]any
		want string
	}{
		"nothing to add":               {"2027-01-01T03:04:05Z", nil, "2027-01-01T03:04:05Z"},
		"a week, when a day starts":    {"2027-01-01T03:04:05Z", map[string]any{"plusDays": 7.0, "atHour": 7.0}, "2027-01-07T18:00:00Z"},
		"the day is the one there":     {"2027-01-01T12:00:00Z", map[string]any{"plusDays": 7.0, "atHour": 7.0}, "2027-01-08T18:00:00Z"},
		"earlier today":                {"2027-01-01T03:04:05Z", map[string]any{"atHour": 7.0}, "2026-12-31T18:00:00Z"},
		"midnight":                     {"2027-01-01T03:04:05Z", map[string]any{"atHour": 0.0}, "2026-12-31T11:00:00Z"},
		"over the end of summer":       {"2027-04-02T18:00:00Z", map[string]any{"plusDays": 2.0}, "2027-04-04T19:00:00Z"},
		"as many hours":                {"2027-04-02T18:00:00Z", map[string]any{"plusHours": 48.0}, "2027-04-04T18:00:00Z"},
		"the day that the clocks go":   {"2027-04-02T18:00:00Z", map[string]any{"plusDays": 1.0, "atHour": 7.0}, "2027-04-03T19:00:00Z"},
		"the day that they go forward": {"2027-09-24T19:00:00Z", map[string]any{"plusDays": 1.0, "atHour": 7.0}, "2027-09-25T18:00:00Z"},
		"the second of a time twice":   {"2027-04-03T14:30:00Z", nil, "2027-04-03T14:30:00Z"},
		"an hour that there isn't":     {"2027-09-24T19:00:00Z", map[string]any{"plusDays": 1.0, "atHour": 2.0}, "2027-09-25T14:00:00Z"},
		"days, and then hours":         {"2027-04-02T18:00:00Z", map[string]any{"plusDays": 1.0, "plusHours": 1.0}, "2027-04-03T20:00:00Z"},
		"hours into the next day":      {"2027-01-01T10:00:00Z", map[string]any{"plusHours": 2.0, "atHour": 7.0}, "2027-01-01T18:00:00Z"},
		"before":                       {"2027-01-01T03:04:05Z", map[string]any{"plusDays": -1.0, "plusHours": -3.0}, "2026-12-31T00:04:05Z"},
		"another time zone":            {"2027-01-01T03:04:05Z", map[string]any{"timeZone": "Europe/London", "atHour": 7.0}, "2027-01-01T07:00:00Z"},
		"the most":                     {"2027-01-01T00:00:00Z", map[string]any{"timeZone": "UTC", "plusDays": 100_000.0}, "2300-10-17T00:00:00Z"},
	} {
		args := map[string]any{"from": at(t, c.from), "timeZone": "Pacific/Auckland"}
		maps.Copy(args, c.args)
		got := Read(args)
		if is, ok := got["time"].(time.Time); !ok || !is.Equal(at(t, c.want)) || is.Location() != time.UTC || len(got) != 1 {
			t.Errorf("%s: it gives %v, and not %s", name, got, c.want)
		}
	}
}

func TestWhatItCannotRead(t *testing.T) {
	for name, wrong := range map[string]map[string]any{
		"no moment": {"from": nil}, "a text": {"from": "2027-01-01T00:00:00Z"},
		"no time zone": {"timeZone": nil}, "an empty one": {"timeZone": ""}, "an unknown one": {"timeZone": "Pacific/Nowhere"},
		"that of the machine": {"timeZone": "Local"}, "a file": {"timeZone": "../../etc/passwd"}, "a number for one": {"timeZone": 12.0},
		"part of a day": {"plusDays": 0.5}, "a text of days": {"plusDays": "7"}, "too many days": {"plusDays": 100_001.0},
		"endless hours": {"plusHours": math.Inf(-1)}, "no number": {"plusHours": math.NaN()}, "too many hours": {"plusHours": -1e300},
		"hour 24": {"atHour": 24.0}, "an hour before the first": {"atHour": -1.0}, "half an hour": {"atHour": 7.5},
	} {
		args := map[string]any{"from": at(t, "2027-01-01T00:00:00Z"), "timeZone": "Pacific/Auckland"}
		maps.Copy(args, wrong)
		if got := Read(args); got != nil {
			t.Errorf("%s: it gives %v", name, got)
		}
	}
}
