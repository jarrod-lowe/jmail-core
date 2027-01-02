// This is the proof that search finds what it should, on invented messages: some of the search trial's, and some of our own
// for searching by meaning. "The proof" in docs/design/SEARCH-DESIGN.md says what it has found.
//
// The messages are stored once in a made-up account, and then all the questions are asked. After that, each deployment asks
// only a few. To ask all of them again:
//
//	SEARCH_PROOF=all rdk-managed/pipeline/deploy-tests.sh test
//
// A question that is reranked costs 0.2 US cents, and all of them together about 12. Codes and addresses aren't, and cost a
// thousandth of a cent.
package smoke_test

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/intake"
	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/internal/madeup/madeuptype"
	"github.com/jarrod-lowe/jmail-core/typekit"
	"golang.org/x/sync/errgroup"
)

const (
	proofAtOnce = 4                // requests
	proofWait   = 2 * time.Minute  // for all the messages to be in the index
	proofTop    = 10               // results, as in the trial
	proofKey    = "search-proof-1" // another number stores all the messages again, beside the old ones
)

// meaningKind is the kind of our own questions, which have none of the message's words. All the other kinds are found by words.
const meaningKind = "meaning"

// proofCase is an invented message, with a question that should find it.
type proofCase struct {
	id, kind      string
	from, address string
	to            string
	at            time.Time
	subject, text string
	question      string
	shared        string // a word, if every message that has it answers the question just as well
	always        bool   // whether each deployment asks it
}

// message is the ID that core gives it, always the same one.
func (c proofCase) message() string {
	return intake.MessageID(madeup.Account, madeuptype.Sample, c.dedupeKey())
}

func (c proofCase) dedupeKey() string { return proofKey + "-" + c.id }

func (c proofCase) has(word string) bool {
	return strings.Contains(strings.ToLower(c.subject+" "+c.text), strings.ToLower(word))
}

// trialCases are 100 of the trial's 1,000 messages: the first of each kind and form, as many as perForm says.
func trialCases(t *testing.T) []proofCase {
	t.Helper()
	var needles []struct {
		Key, Class, From, Subject, Body, Query, Lang string
		Name                                         string `json:"from_name"`
		To                                           []string
		Date                                         int64
	}
	readJSON(t, "../../spikes/search/needles.json", &needles)
	perForm := map[string]int{"non_english": 3, "stemming": 1, "address": 30, "codes": 6}
	had := map[string]int{}
	var all []proofCase
	for _, n := range needles {
		c := proofCase{
			id: strings.ReplaceAll(n.Key, ":", "-"), kind: n.Class, from: n.Name, address: n.From, at: time.Unix(n.Date, 0).UTC(),
			subject: n.Subject, text: n.Body, question: n.Query,
		}
		if strings.Contains(c.question, "@") {
			c.kind = "address" // the trial's name for it is that of a type of message
		}
		form := c.kind
		switch c.kind {
		case "non_english":
			form += n.Lang
			c.shared = n.Query
		case "stemming": // "invoices", and the message has only "invoice". The trial asked just that word too
			c.question = strings.Fields(n.Query)[0]
			c.shared = strings.Fields(n.Subject)[1]
			form += c.shared
		case "codes":
			form += codeForm(n.Query)
		}
		if had[form]++; had[form] > perForm[c.kind] {
			continue
		}
		c.to = n.To[0]
		c.always = had[form] == 1 && !slices.ContainsFunc(all, func(o proofCase) bool { return o.kind == c.kind })
		all = append(all, c)
	}
	return all
}

var (
	oneDigit  = regexp.MustCompile(`[0-9]`)
	oneLetter = regexp.MustCompile(`[A-Z]`)
)

// codeForm is the form of a code, such as AA9999. An amount of money has one form, however long it is.
func codeForm(code string) string {
	if strings.HasPrefix(code, "$") {
		return "$"
	}
	return oneDigit.ReplaceAllString(oneLetter.ReplaceAllString(code, "A"), "9")
}

// meaningCases are our own.
func meaningCases(t *testing.T) []proofCase {
	t.Helper()
	var messages []struct {
		ID, From, Subject, Text, Question string
		Always                            bool
	}
	readJSON(t, "testdata/meaning.json", &messages)
	all := make([]proofCase, len(messages))
	for i, m := range messages {
		all[i] = proofCase{
			id: "meaning-" + strings.ReplaceAll(m.ID, " ", "-"), kind: meaningKind, from: m.From,
			address: strings.ToLower(strings.ReplaceAll(m.From, " ", ".")) + "@example.com", to: madeup.Address,
			at:      time.Date(2025, 3, 1+i, 9, 0, 0, 0, time.UTC),
			subject: m.Subject, text: m.Text, question: m.Question, always: m.Always,
		}
	}
	return all
}

func readJSON(t *testing.T, file string, to any) {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, to); err != nil {
		t.Fatal(err)
	}
}

// placeOf is where the first result is that answers the question, counted from 1, or 0 if the first ten don't. What is asked
// with words has to be found by them.
func placeOf(c proofCase, all []proofCase, got searchResults) int {
	answers := map[string]bool{c.message(): true}
	if c.shared != "" {
		for _, other := range all {
			answers[other.message()] = answers[other.message()] || other.has(c.shared)
		}
	}
	for i, result := range got.Results[:min(len(got.Results), proofTop)] {
		if (c.kind == meaningKind || slices.Contains(result.FoundBy, "words")) &&
			slices.ContainsFunc(result.Messages, func(id string) bool { return answers[id] }) {
			return i + 1
		}
	}
	return 0
}

// proofScore is how the questions of one kind did.
type proofScore struct{ asked, first, found int }

// scores sums up the places of the questions, by their kind.
func scores(asked []proofCase, places []int) map[string]proofScore {
	by := map[string]proofScore{}
	for i, c := range asked {
		s := by[c.kind]
		s.asked++
		if places[i] == 1 {
			s.first++
		}
		if places[i] > 0 {
			s.found++
		}
		by[c.kind] = s
	}
	return by
}

// ask gives the place of each question's answer, and how long each search took. It logs how many were reranked.
func ask(t *testing.T, questions, all []proofCase) (places []int, took []time.Duration) {
	t.Helper()
	places, took = make([]int, len(questions)), make([]time.Duration, len(questions))
	var toRerank, reranked atomic.Int32
	var group errgroup.Group
	group.SetLimit(proofAtOnce)
	for i, c := range questions {
		group.Go(func() error {
			start := time.Now()
			got := search(t, c.question)
			took[i] = time.Since(start)
			places[i] = placeOf(c, all, got)
			if got.Reranked != nil {
				toRerank.Add(1)
				if *got.Reranked {
					reranked.Add(1)
				}
			}
			return nil
		})
	}
	_ = group.Wait() // search fails the test itself
	if t.Failed() {
		t.FailNow()
	}
	t.Logf("of %d searches, %d were to be reranked, and %d were", len(questions), toRerank.Load(), reranked.Load())
	return places, took
}

func (c proofCase) store(t *testing.T, client *typekit.Client) error {
	stored, err := client.Store(t.Context(), madeup.Account, typekit.Message{
		Envelope: contract.Envelope{
			DedupeKey: c.dedupeKey(), DeliveryID: "d1", Direction: contract.DirectionIn, SortAt: c.at,
			SenderVerified: contract.VerifiedUnknown, Title: c.subject,
			Participants: []contract.Participant{
				{Role: contract.RoleFrom, Name: c.from, Address: contract.Address{Kind: madeup.AddressKind, Value: c.address}},
				{Role: contract.RoleTo, Address: contract.Address{Kind: madeup.AddressKind, Value: c.to}},
			},
		},
		Content: contract.Content{
			Display: contract.Display{Text: c.text}, Text: contract.Text{Subject: c.subject, Body: c.text, Full: c.text},
		},
		Files: []typekit.File{{ID: "raw", Role: contract.FileRaw, MediaType: "text/plain", Charset: "utf-8", Data: []byte(c.text)}},
	})
	if err == nil && stored.MessageID != c.message() {
		err = fmt.Errorf("%s has another ID than it should", c.id)
	}
	return err
}

// storeAll stores the messages, which changes nothing for one that is there, and waits until all are in the index.
func storeAll(t *testing.T, all []proofCase) {
	t.Helper()
	client := typekitClient(t)
	if err := client.Register(t.Context(), madeuptype.Manifest(madeuptype.Sample)); err != nil {
		t.Fatal(err)
	}
	var group errgroup.Group
	group.SetLimit(proofAtOnce)
	for _, c := range all {
		group.Go(func() error { return c.store(t, client) })
	}
	if err := group.Wait(); err != nil {
		t.Fatal(err)
	}
	// Messages can be indexed in any order, so each has to be there before any question counts. What it says finds it, whatever
	// the scores will be. In quotes, as that isn't reranked, and so costs next to nothing.
	left := all
	for start := time.Now(); ; time.Sleep(4 * time.Second) {
		beMember(t) // each round has up to 130 searches, and there is a limit on them in an hour
		there := make([]bool, len(left))
		var group errgroup.Group
		group.SetLimit(proofAtOnce)
		for i, c := range left {
			group.Go(func() error {
				there[i] = search(t, `"`+c.subject+" "+c.text+`"`).hasAnywhere(c.message())
				return nil
			})
		}
		_ = group.Wait() // search fails the test itself
		if t.Failed() {
			t.FailNow()
		}
		var missing []proofCase
		for i, c := range left {
			if !there[i] {
				missing = append(missing, c)
			}
		}
		if left = missing; len(left) == 0 {
			return
		}
		if time.Since(start) > proofWait {
			t.Fatalf("%d messages aren't in the index, or can't be found by all that they say", len(left))
		}
	}
}

func (r searchResults) hasAnywhere(message string) bool {
	for _, one := range r.Results {
		if slices.Contains(one.Messages, message) {
			return true
		}
	}
	return false
}

func TestCoreSearchProof(t *testing.T) {
	beMember(t)
	all := append(meaningCases(t), trialCases(t)...)
	few := slices.DeleteFunc(slices.Clone(all), func(c proofCase) bool { return !c.always })
	if os.Getenv("SEARCH_PROOF") != "all" {
		if places, _ := ask(t, few, all); !slices.Contains(places, 0) {
			return
		}
		t.Log("not all of a few questions are answered, as when the messages aren't there yet. So they are stored, and all are asked")
	}
	storeAll(t, all)
	beMember(t) // for the limit, as in storeAll
	places, took := ask(t, all, all)
	for kind, s := range scores(all, places) {
		t.Logf("%s: %d of %d were in the first %d, and %d were first", kind, s.found, s.asked, proofTop, s.first)
	}
	slices.Sort(took)
	t.Logf("with %d searches at once, half took up to %s, and the slowest %s", proofAtOnce,
		took[len(took)/2].Round(time.Millisecond), took[len(took)-1].Round(time.Millisecond))
	for i, c := range all {
		switch {
		case places[i] > 0:
		case c.kind == meaningKind && !c.always: // nobody promises these, so this only says how they do
			t.Logf("not found by meaning: %s", c.question)
		default:
			t.Errorf("not found, of the kind %s: %s", c.kind, c.question)
		}
	}
}
