package searchindex

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/chunks"
	"github.com/jarrod-lowe/jmail-core/internal/titantest"
	"github.com/jarrod-lowe/jmail-core/internal/vectortest"
)

func from(name string) contract.Address {
	return contract.Address{Kind: "madeup", Value: name + "@madeup.example"}
}

func TestFilters(t *testing.T) {
	fake := vectortest.New(t)
	s := searcher(fake, "en")
	if _, err := Ensure(t.Context(), s.Client, s.Bucket, "a1", "en"); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	for i, name := range []string{"sam", "kim", "sam", "pat"} {
		m := Message{ID: fmt.Sprint("m", i), Type: "madeup", At: start.Add(time.Duration(i) * time.Second), Text: "roof", Participants: []contract.Participant{
			{Role: contract.RoleFrom, Address: from(name)}, {Role: contract.RoleTo, Address: from("me")},
		}}
		if err := Put(t.Context(), s.Client, s.Bucket, "a1", "en", m, []chunks.Chunk{{Key: "0"}}, [][]float32{titantest.Vector("roof")}); err != nil {
			t.Fatal(err)
		}
	}
	after := func(n int) time.Time { return start.Add(time.Duration(n) * time.Second) }
	for name, c := range map[string]struct {
		filter Filter
		want   string
	}{
		"none":                    {Filter{}, "m0 m1 m2 m3"},
		"a sender":                {Filter{From: []contract.Address{from("sam")}}, "m0 m2"},
		"two senders":             {Filter{From: []contract.Address{from("kim"), from("pat")}}, "m1 m3"},
		"to isn't from":           {Filter{From: []contract.Address{from("me")}}, ""},
		"another kind":            {Filter{From: []contract.Address{{Kind: "other", Value: from("sam").Value}}}, ""},
		"since":                   {Filter{Since: after(1)}, "m1 m2 m3"},
		"before":                  {Filter{Before: after(1)}, "m0"},
		"a time":                  {Filter{Since: after(1), Before: after(3)}, "m1 m2"},
		"a sender within a time":  {Filter{From: []contract.Address{from("sam")}, Since: after(1), Before: after(3)}, "m2"},
		"messages":                {Filter{Messages: []string{"m0", "m2", "m9"}}, "m0 m2"},
		"all":                     {Filter{Messages: []string{"m0", "m1", "m2"}, From: []contract.Address{from("sam")}, Since: after(1), Before: after(3)}, "m2"},
		"a sender and a late end": {Filter{From: []contract.Address{from("sam")}, Before: after(9)}, "m0 m2"},
	} {
		if c.filter.IsEmpty() != (name == "none") {
			t.Errorf("%s: empty is %v", name, c.filter.IsEmpty())
		}
		vector := titantest.Vector("roof")
		for way, search := range map[string]func() ([]Found, error){
			"words":   func() ([]Found, error) { return s.ByWords(t.Context(), "roof", 10, c.filter) },
			"meaning": func() ([]Found, error) { return s.ByMeaning(t.Context(), vector, 10, c.filter) },
			"both":    func() ([]Found, error) { return s.ByBoth(t.Context(), "roof", vector, 10, c.filter) },
		} {
			found, err := search()
			var ids []string
			for _, f := range found {
				ids = append(ids, f.Message)
			}
			if got := strings.Join(ids, " "); err != nil || got != c.want {
				t.Errorf("%s, by %s: it found %q, not %q, with the error %v", name, way, got, c.want, err)
			}
		}
	}
}

// A search by meaning says how far off each message is, at its nearest.
func TestDistances(t *testing.T) {
	fake, _ := put(t, "en", message(), 3)
	found, err := searcher(fake, "en").ByMeaning(t.Context(), titantest.Vector("other"), 10, Filter{})
	if err != nil || len(found) != 1 || found[0].Distance <= 0 {
		t.Errorf("it found %v, with the error %v", found, err)
	}
	if found, err = searcher(fake, "en").ByWords(t.Context(), "budget", 10, Filter{}); err != nil || len(found) != 1 || found[0].Distance != 0 {
		t.Errorf("by words it found %v, with the error %v", found, err)
	}
}
