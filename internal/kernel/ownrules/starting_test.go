package ownrules

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"reflect"
	"slices"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
)

// stepsOfEachRev has a hash of the steps of every version that a starting rule has had: the first is rev 1. A client goes by the
// rev to see that the steps changed. So if you change the steps, raise the rule's rev and add a hash here, and leave the others.
var stepsOfEachRev = map[string][]string{
	"suspect-mail":        {"7dbe6fb2e26e7896"},
	"github":              {"40dc3f7d0c91f58c"},
	"blocked-senders":     {"8cc39dd393972f67"},
	"replies-to-you":      {"d737df5ce440817b"},
	"more-spam":           {"7f79b6acb8827135"},
	"join":                {"a62206c9517fa1ec"},
	"answers":             {"ed810d4a8caa1f02"},
	"back-again":          {"cf495d55332fa429"},
	"where-you-wrote-it":  {"8045a99fefe12cd9"},
	"new-thread-of-yours": {"d9297f6e2fe72588"},
	"its-time":            {"a30edb541c9beacd", "9dd63438a18d5e62"},
	"archived-is-seen":    {"be3ccdde0e8024cf"},
}

func TestOtherStepsHaveAnotherRev(t *testing.T) {
	for _, r := range starting() {
		data, err := json.Marshal(r.Steps, json.Deterministic(true))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		now, had := hex.EncodeToString(sum[:8]), stepsOfEachRev[r.ID]
		if len(had) != r.From.Rev || had[len(had)-1] != now {
			t.Errorf("%s has rev %d and the hash %s, and stepsOfEachRev has %q", r.ID, r.From.Rev, now, had)
		}
	}
}

// release makes the starting rules others until the test ends, as another release would.
func release(t *testing.T, change func([]rules.StartingRule) []rules.StartingRule) {
	t.Helper()
	was := rules.Starting
	t.Cleanup(func() { rules.Starting = was })
	rules.Starting = change(slices.Clone(was))
}

// joinTwo is a release that gives "Join" other steps, which are those here.
func joinTwo(t *testing.T) []Step {
	t.Helper()
	other := steps(t, asksMessage+`,`+ifIncoming)
	release(t, func(all []rules.StartingRule) []rules.StartingRule {
		i := slices.IndexFunc(all, func(r rules.StartingRule) bool { return r.ID == "join" })
		all[i].Rev, all[i].Steps = 2, Rule{Steps: other}.engines().Steps
		return all
	})
	return other
}

func TestTheVersionOfTheStartingRules(t *testing.T) {
	version := func() string {
		t.Helper()
		v, err := StartingVersion()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	seen := []string{version()}
	if version() != seen[0] {
		t.Error("it isn't the same twice")
	}
	for name, change := range map[string]func([]rules.StartingRule) []rules.StartingRule{
		"another name":    func(all []rules.StartingRule) []rules.StartingRule { all[0].Name = "Other"; return all },
		"another order":   func(all []rules.StartingRule) []rules.StartingRule { all[0], all[1] = all[1], all[0]; return all },
		"one more":        func(all []rules.StartingRule) []rules.StartingRule { return append(all, all[0]) },
		"another version": func(all []rules.StartingRule) []rules.StartingRule { all[0].Rev++; return all },
	} {
		release(t, change)
		if v := version(); slices.Contains(seen, v) {
			t.Errorf("%s leaves it as it was", name)
		} else {
			seen = append(seen, v)
		}
	}
}

func TestTakingANewVersion(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	w.runs()
	other := joinTwo(t)
	if from := *w.listed("join").From; from != (From{"join", 1, false}) {
		t.Errorf("before it is taken, it is from %+v", from)
	}
	r := w.changes("join", Change{Steps: other, From: &From{ID: "join", Rev: 2}})
	if *r.From != (From{"join", 2, false}) || !reflect.DeepEqual(r.Steps, other) {
		t.Errorf("it is %+v, from %+v", r, r.From)
	}
	w.are("its place", "suspect-mail github blocked-senders replies-to-you more-spam join answers back-again")
	if got := w.listed("join"); !reflect.DeepEqual(got.From, r.From) {
		t.Errorf("what is stored is from %+v", got.From)
	}
}

func TestKeepingYourOwnSteps(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	mine := steps(t, asksMessage)
	w.changes("join", Change{Steps: mine})
	joinTwo(t)
	r := w.changes("join", Change{From: &From{ID: "join", Rev: 2}})
	if *r.From != (From{"join", 2, true}) || !reflect.DeepEqual(r.Steps, mine) {
		t.Errorf("it is %+v, from %+v", r, r.From)
	}
	// Steps that nobody edited, but that aren't the new ones, are edited too from then on.
	w.changes("join", Change{Steps: startingRule("join").Steps})
	if from := *w.listed("join").From; from.Edited {
		t.Errorf("with the steps of the new version, it is from %+v", from)
	}
}

// The steps of a version that core no longer has can't be compared with.
func TestEditingACopyOfAnOldVersion(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	was := w.listed("join").Steps
	w.runs()
	other := joinTwo(t)
	if r := w.changes("join", Change{Steps: was}); r.From.Edited {
		t.Error("the same steps make it edited")
	}
	if r := w.changes("join", Change{Steps: other}); *r.From != (From{"join", 1, true}) {
		t.Errorf("it is from %+v", r.From)
	}
}

func TestPuttingAStartingRuleBack(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	r, err := w.changer().Delete(t.Context(), "join")
	if err != nil {
		t.Fatal(err)
	}
	r.From = &From{ID: "join", Rev: 1, Edited: true} // whatever this says of edited, core works it out
	if r, err = w.changer().Create(t.Context(), "k", r, Position{Before: "answers"}); err != nil || r.From.Edited {
		t.Errorf("it is %+v, with the error %v", r, err)
	}
	w.are("back", "suspect-mail github blocked-senders replies-to-you more-spam join answers back-again")

	// A rule of the account's own could have its ID, so a copy can have another.
	other := good(t, "join-2")
	other.From = &From{ID: "join", Rev: 1}
	if r, err = w.changer().Create(t.Context(), "k2", other, Position{At: Last}); err != nil || *r.From != (From{"join", 1, true}) {
		t.Errorf("it is %+v, with the error %v", r, err)
	}
}

func TestARuleFromNowhere(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	joinTwo(t)
	for name, c := range map[string]struct {
		from From
		want Mistake
	}{
		"no such rule":         {From{ID: "z", Rev: 1}, Mistake{"/from/id", notThere}},
		"one after everything": {From{ID: "no-place", Rev: 1}, Mistake{"/from/id", notThere}},
		"an old version":       {From{ID: "join", Rev: 1}, Mistake{"/from/rev", notCurrent}},
		"one to come":          {From{ID: "join", Rev: 3}, Mistake{"/from/rev", notCurrent}},
	} {
		_, err := w.changer().Change(t.Context(), "join", Change{From: &c.from})
		refused(t, name, err, c.want)
		r := good(t, "a")
		r.From = &c.from
		_, err = w.changer().Create(t.Context(), "k", r, Position{Before: "z"})
		refused(t, name+", in a new rule", err, c.want, Mistake{"/position/before", notThere})
	}
	if n := len(w.stored()); n != 0 {
		t.Errorf("there are %d rows", n)
	}
}

// startingRule is one of the starting rules, as an account is given it.
func startingRule(id string) Rule {
	return starting()[slices.IndexFunc(starting(), func(r Rule) bool { return r.ID == id })]
}

// listed is one of the account's rules, as they are listed.
func (w *world) listed(id string) Rule {
	w.Helper()
	lists, err := Read(w.Context(), w.client, "main", account)
	if err != nil {
		w.Fatal(err)
	}
	i := slices.IndexFunc(lists[0].Rules, func(r Rule) bool { return r.ID == id })
	if i < 0 {
		w.Fatalf("there is no %s", id)
	}
	return lists[0].Rules[i]
}
