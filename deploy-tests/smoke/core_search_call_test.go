// These are the tests of search, a call of the API core. The pipeline runs them against each environment after it has
// deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// Each search costs a little, as it asks the model for a vector. One that is reranked costs 0.2 US cents, so what only waits for
// the index searches in quotes, which isn't. Each run leaves a small message in a made-up account, as
// nothing may delete it yet.
package smoke_test

import (
	"crypto/rand"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/internal/madeup/madeuptype"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
	"github.com/jarrod-lowe/jmail-core/typekit"
)

type searchResults struct {
	Results []struct {
		Thread   listedThread `json:"thread"`
		Messages []string     `json:"messages"`
		FoundBy  []string     `json:"foundBy"`
	} `json:"results"`
	SearchedByMeaning bool       `json:"searchedByMeaning"`
	CompleteBackTo    *time.Time `json:"completeBackTo"`
	Incomplete        bool       `json:"incomplete"`
	Reranked          *bool      `json:"reranked"` // nil if it wasn't to be
}

func searching(account, text string) smoke.CoreSearchRequest {
	return smoke.CoreSearchRequest{Acct: account, Body: map[string]any{"text": text}}
}

func search(t *testing.T, text string) searchResults {
	t.Helper()
	return searchWith(t, map[string]any{"text": text})
}

func searchWith(t *testing.T, body map[string]any) searchResults {
	t.Helper()
	return searchIn(t, madeup.Account, body)
}

func searchIn(t *testing.T, account string, body map[string]any) searchResults {
	t.Helper()
	start := time.Now()
	reply := loggedIn(t).Search(smoke.CoreSearchRequest{Acct: account, Body: body})
	took := time.Since(start)
	reply.Answered()
	fits(t, "search", reply)
	if reply.Status != http.StatusOK {
		t.Fatalf("the status is %d, not 200", reply.Status)
	}
	t.Logf("a search took %s", took.Round(time.Millisecond))
	var got searchResults
	reply.JSON(&got)
	if got.SearchedByMeaning != (body["text"] != nil) {
		t.Errorf("whether it searched by meaning is %v", got.SearchedByMeaning)
	}
	return got
}

// ids are those of the messages that were found, the best first.
func (r searchResults) ids() (all []string) {
	for _, one := range r.Results {
		all = append(all, one.Messages...)
	}
	return all
}

// has says whether a search found a message by its words.
func (r searchResults) has(stored typekit.Stored) bool {
	for _, one := range r.Results {
		if one.Thread.ID == stored.ThreadID {
			return slices.Contains(one.Messages, stored.MessageID) && slices.Contains(one.FoundBy, "words")
		}
	}
	return false
}

// aWord is a new one each time, as the account has the messages of earlier runs too. It has no digit, which would make a code of
// it.
func aWord() string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r - '0' + 'a'
		}
		return r
	}, strings.ToLower(rand.Text()))
}

func TestCoreSearchFindsANewMessage(t *testing.T) {
	beMember(t)
	client := typekitClient(t)
	if err := client.Register(t.Context(), madeuptype.Manifest(madeuptype.Sample)); err != nil {
		t.Fatal(err)
	}
	word := aWord()
	text := "Made up. The " + word + " is under the bridge."
	stored, err := client.Store(t.Context(), madeup.Account, typekit.Message{
		Envelope: contract.Envelope{
			DedupeKey: "made-up-" + word, DeliveryID: "d1", Direction: contract.DirectionIn, SortAt: time.Now(),
			SenderVerified: contract.VerifiedUnknown, Title: "Made up",
		},
		Content: contract.Content{Display: contract.Display{Text: text}, Text: contract.Text{Body: text, Full: text}},
		Files:   []typekit.File{{ID: "raw", Role: contract.FileRaw, MediaType: "text/plain", Charset: "utf-8", Data: []byte(text)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// It is in the index within seconds, or a little more just after a deployment.
	for try := 1; !search(t, `"`+word+`"`).has(stored); try++ {
		if try == 15 {
			t.Fatal("a search in quotes doesn't find the message by its words")
		}
		time.Sleep(4 * time.Second)
	}
	// In quotes, AWS merges what it finds. This is the other way.
	if !search(t, "where is the "+word).has(stored) {
		t.Error("a search doesn't find the message by its words")
	}
}

// storeFrom stores a message from a sender that nothing else has. It is stored once, and is then the same for each run.
func storeFrom(t *testing.T, client *typekit.Client, sender, key, text string, at time.Time) typekit.Stored {
	t.Helper()
	stored, err := client.Store(t.Context(), madeup.Account, typekit.Message{
		Envelope: contract.Envelope{
			DedupeKey: sender + "-" + key, DeliveryID: "d1", Direction: contract.DirectionIn, SortAt: at,
			SenderVerified: contract.VerifiedUnknown, Title: "Made up",
			Participants: []contract.Participant{{Role: contract.RoleFrom, Address: contract.Address{
				Kind: madeup.AddressKind, Value: sender + "@madeup.example",
			}}},
		},
		Content: contract.Content{Display: contract.Display{Text: text}, Text: contract.Text{Body: text, Full: text}},
		Files:   []typekit.File{{ID: "raw", Role: contract.FileRaw, MediaType: "text/plain", Charset: "utf-8", Data: []byte(text)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return stored
}

// fromSender is a filter for the messages of storeFrom, with what else this says.
func fromSender(sender string, more map[string]any) map[string]any {
	filters := map[string]any{"from": []map[string]string{{"kind": madeup.AddressKind, "value": sender + "@madeup.example"}}}
	maps.Copy(filters, more)
	return filters
}

// untilTwo waits until the index has both messages of a sender. By meaning, all that fits a filter is found, whatever it says.
// The text is in quotes, so that waiting costs next to nothing.
func untilTwo(t *testing.T, sender, text string) {
	t.Helper()
	for try := 1; len(searchWith(t, map[string]any{"text": `"` + text + `"`, "filters": fromSender(sender, nil)}).Results) != 2; try++ {
		if try == 15 {
			t.Fatal("a search doesn't find both messages of the sender")
		}
		time.Sleep(4 * time.Second)
	}
}

func TestCoreSearchFilters(t *testing.T) {
	beMember(t)
	client := typekitClient(t)
	if err := client.Register(t.Context(), madeuptype.Manifest(madeuptype.Sample)); err != nil {
		t.Fatal(err)
	}
	const sender = "search-filters"
	day := time.Date(2025, 2, 1, 9, 0, 0, 0, time.UTC)
	older := storeFrom(t, client, sender, "older", "The marmalade is on the top shelf.", day).MessageID
	newer := storeFrom(t, client, sender, "newer", "The ladder is behind the shed.", day.AddDate(0, 0, 1)).MessageID
	between := day.Add(time.Hour).Format(time.RFC3339)
	since, before := map[string]any{"since": between}, map[string]any{"before": between}

	// This needs no index, so it is right at once.
	for name, c := range map[string]struct {
		filters map[string]any
		want    []string
	}{
		"a sender":        {nil, []string{newer, older}},
		"a sender since":  {since, []string{newer}},
		"a sender before": {before, []string{older}},
	} {
		got := searchWith(t, map[string]any{"filters": fromSender(sender, c.filters)})
		if !slices.Equal(got.ids(), c.want) || got.CompleteBackTo != nil {
			t.Errorf("%s, with no text: it lists %v, not %v", name, got.ids(), c.want)
		}
	}

	where := "where is the jam"
	untilTwo(t, sender, where)
	for name, c := range map[string]struct {
		filters map[string]any
		want    string
	}{"since": {since, newer}, "before": {before, older}} {
		got := searchWith(t, map[string]any{"text": where, "filters": fromSender(sender, c.filters)})
		if !slices.Equal(got.ids(), []string{c.want}) {
			t.Errorf("%s: it finds %v, not %s", name, got.ids(), c.want)
		}
	}

	// The account has more than one window has, and these two are among its oldest.
	long := map[string]any{"text": "the marmalade on the top shelf", "filters": map[string]any{"since": "2025-01-01T00:00:00Z"}}
	got := searchWith(t, long)
	// Search answers without the second model too, so nobody would notice if that never worked. It can be slow once or twice.
	for try := 1; got.Reranked == nil || !*got.Reranked; try++ {
		if try == 3 {
			t.Error("no search is reranked")
			break
		}
		got = searchWith(t, long)
	}
	if !slices.Contains(got.ids(), older) {
		t.Error("a search of a long time doesn't find the message")
	}
	if got.CompleteBackTo != nil {
		t.Logf("it looked at all back to %s", got.CompleteBackTo.Format(time.DateOnly))
	}
}

// Two messages, each with a thread of its own, are searched for by what their threads are. They end as they were: unseen, in
// the inbox, and without labels.
func TestCoreSearchFiltersByThread(t *testing.T) {
	label, _, _ := twoLabels(t)
	client := typekitClient(t)
	if err := client.Register(t.Context(), madeuptype.Manifest(madeuptype.Sample)); err != nil {
		t.Fatal(err)
	}
	const sender = "search-threads"
	day := time.Date(2025, 2, 3, 9, 0, 0, 0, time.UTC)
	one := storeFrom(t, client, sender, "one", "The accordion is in the attic.", day)
	two := storeFrom(t, client, sender, "two", "The canoe is under the veranda.", day.AddDate(0, 0, 1))
	change := func(threads ...map[string]any) int {
		reply := loggedIn(t).ModifyThreads(marking(madeup.Account, rand.Text(), threads...))
		return reply.Status
	}
	known := arrivedOf(t, one.ThreadID)
	asItWas := func(thread string) map[string]any {
		return map[string]any{
			"id": thread, "arrived": arrivedOf(t, thread), "place": "inbox", "takeOff": []string{label.ID, "flagged"}, "seen": false,
		}
	}
	first, second := asItWas(one.ThreadID), asItWas(two.ThreadID)
	defer func() { // it isn't a Cleanup, as no request can be made in one
		if status := change(first, second); status != http.StatusOK {
			t.Errorf("the threads aren't as they were: the status is %d", status)
		}
	}()
	is(t, "as they were", modifyThreads(t, madeup.Account, rand.Text(), first, second), http.StatusOK) // if a run broke off
	where := "where is the musical instrument"
	untilTwo(t, sender, where)

	look := func(what string, filters map[string]any, text string, want ...string) searchResults {
		t.Helper()
		body := map[string]any{"filters": filters}
		if text != "" {
			body["text"] = text
		}
		got := searchWith(t, body)
		ids := got.ids()
		if slices.Sort(ids); !slices.Equal(ids, slices.Sorted(slices.Values(want))) {
			t.Errorf("%s: it finds %v, not %v", what, ids, want)
		}
		return got
	}
	finds := func(what string, filters map[string]any, text string, want ...string) {
		t.Helper()
		if look(what, filters, text, want...).Incomplete {
			t.Errorf("%s: it says that it is incomplete", what)
		}
	}
	// A change counts at once, as the index has nothing of it.
	is(t, "put on", modifyThreads(t, madeup.Account, rand.Text(), map[string]any{
		"id": one.ThreadID, "arrived": known, "putOn": []string{label.ID, "flagged"}, "seen": true,
	}), http.StatusOK)
	labelled := map[string]any{"labels": []string{label.ID}, "flagged": true}
	finds("a label and the flag", labelled, where, one.MessageID)
	finds("in quotes", labelled, `"accordion"`, one.MessageID)
	finds("no text", fromSender(sender, labelled), "", one.MessageID)
	// Each deployment leaves more mail that is unseen and in the inbox, so these say incomplete once there is very much of it.
	look("unseen", fromSender(sender, map[string]any{"unseen": true}), where, two.MessageID)
	look("the inbox", fromSender(sender, map[string]any{"places": []string{"inbox"}, "since": "2025-02-03T00:00:00Z", "before": "2025-02-05T00:00:00Z"}),
		where, one.MessageID, two.MessageID)
	is(t, "to the trash", modifyThreads(t, madeup.Account, rand.Text(), map[string]any{
		"id": one.ThreadID, "arrived": known, "place": "trash",
	}), http.StatusOK)
	finds("not in the trash", fromSender(sender, nil), where, two.MessageID)
	finds("the trash", fromSender(sender, map[string]any{"places": []string{"trash"}, "labels": []string{label.ID}}), where, one.MessageID)

	wrong := searching(madeup.Account, where)
	wrong.Body = map[string]any{"text": where, "filters": map[string]any{"labels": []string{noLabel}}}
	isNotFound(t, "no such label", loggedIn(t).Search(wrong))
	wrong.Body = map[string]any{"text": where, "filters": map[string]any{"places": []string{"all"}}}
	wrongAt(t, loggedIn(t).Search(wrong), http.StatusBadRequest, "invalidRequest", "body", "/filters/places/0")
}

func TestCoreSearchInAnotherAccount(t *testing.T) {
	beMember(t)
	for _, account := range []string{madeup.OtherAccount, "madeup0"} {
		reply := loggedIn(t).Search(searching(account, "made up"))
		reply.Answered()
		fits(t, "search", reply)
		isNotFound(t, "another account", reply)
	}
}

func TestCoreSearchForNothing(t *testing.T) {
	beMember(t)
	reply := loggedIn(t).Search(searching(madeup.Account, " "))
	reply.Answered()
	fits(t, "search", reply)
	wrongAt(t, reply, http.StatusBadRequest, "invalidRequest", "body", "/text")
}

func TestCoreSearchNeedsOurLogin(t *testing.T) {
	needsOurLogin(t, func(client smoke.CoreClient) *deploytest.Reply {
		return client.Search(searching(madeup.Account, "made up"))
	})
}
