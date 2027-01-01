// These are the tests of search, a call of the API core. The pipeline runs them against each environment after it has
// deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// Each search costs a little, as it asks the model for a vector. Each run leaves a small message in a made-up account, as
// nothing may delete it yet.
package smoke_test

import (
	"crypto/rand"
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
	start := time.Now()
	reply := loggedIn(t).Search(smoke.CoreSearchRequest{Acct: madeup.Account, Body: body})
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

// has says whether a search found a message by its words.
func (r searchResults) has(stored typekit.Stored) bool {
	for _, one := range r.Results {
		if one.Thread.ID == stored.ThreadID {
			return slices.Contains(one.Messages, stored.MessageID) && slices.Contains(one.FoundBy, "words")
		}
	}
	return false
}

// The word is a new one each time, as the account has the messages of earlier runs too. It has no digit, which would make
// a code of it.
func TestCoreSearchFindsANewMessage(t *testing.T) {
	beMember(t)
	client := typekitClient(t)
	if err := client.Register(t.Context(), madeuptype.Manifest(madeuptype.Sample)); err != nil {
		t.Fatal(err)
	}
	word := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r - '0' + 'a'
		}
		return r
	}, strings.ToLower(rand.Text()))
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
	for try := 1; !search(t, "where is the "+word).has(stored); try++ {
		if try == 15 {
			t.Fatal("a search doesn't find the message by its words")
		}
		time.Sleep(4 * time.Second)
	}
	// In quotes, AWS merges what it finds.
	if !search(t, `"`+word+`"`).has(stored) {
		t.Error("a search in quotes doesn't find the message by its words")
	}
}

// The two messages are stored once, and are then the same for each run. Nothing else is from their sender.
func TestCoreSearchFilters(t *testing.T) {
	beMember(t)
	client := typekitClient(t)
	if err := client.Register(t.Context(), madeuptype.Manifest(madeuptype.Sample)); err != nil {
		t.Fatal(err)
	}
	sender := contract.Address{Kind: madeup.AddressKind, Value: "search-filters@madeup.example"}
	day := time.Date(2025, 2, 1, 9, 0, 0, 0, time.UTC)
	store := func(key, text string, at time.Time) string {
		stored, err := client.Store(t.Context(), madeup.Account, typekit.Message{
			Envelope: contract.Envelope{
				DedupeKey: "search-filters-" + key, DeliveryID: "d1", Direction: contract.DirectionIn, SortAt: at,
				SenderVerified: contract.VerifiedUnknown, Title: "Made up",
				Participants: []contract.Participant{{Role: contract.RoleFrom, Address: sender}},
			},
			Content: contract.Content{Display: contract.Display{Text: text}, Text: contract.Text{Body: text, Full: text}},
			Files:   []typekit.File{{ID: "raw", Role: contract.FileRaw, MediaType: "text/plain", Charset: "utf-8", Data: []byte(text)}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return stored.MessageID
	}
	older := store("older", "The marmalade is on the top shelf.", day)
	newer := store("newer", "The ladder is behind the shed.", day.AddDate(0, 0, 1))
	ids := func(got searchResults) (all []string) {
		for _, one := range got.Results {
			all = append(all, one.Messages...)
		}
		return all
	}
	from := []map[string]string{{"kind": sender.Kind, "value": sender.Value}}
	between := day.Add(time.Hour).Format(time.RFC3339)

	// This needs no index, so it is right at once.
	for name, c := range map[string]struct {
		filters map[string]any
		want    []string
	}{
		"a sender":        {map[string]any{"from": from}, []string{newer, older}},
		"a sender since":  {map[string]any{"from": from, "since": between}, []string{newer}},
		"a sender before": {map[string]any{"from": from, "before": between}, []string{older}},
	} {
		if got := searchWith(t, map[string]any{"filters": c.filters}); !slices.Equal(ids(got), c.want) || got.CompleteBackTo != nil {
			t.Errorf("%s, with no text: it lists %v, not %v", name, ids(got), c.want)
		}
	}

	// By meaning, all that fits the filter is found, whatever it says.
	where := "where is the jam"
	for try := 1; len(searchWith(t, map[string]any{"text": where, "filters": map[string]any{"from": from}}).Results) != 2; try++ {
		if try == 15 {
			t.Fatal("a search doesn't find both messages of the sender")
		}
		time.Sleep(4 * time.Second)
	}
	for name, c := range map[string]struct {
		filters map[string]any
		want    string
	}{
		"since":  {map[string]any{"from": from, "since": between}, newer},
		"before": {map[string]any{"from": from, "before": between}, older},
	} {
		if got := searchWith(t, map[string]any{"text": where, "filters": c.filters}); !slices.Equal(ids(got), []string{c.want}) {
			t.Errorf("%s: it finds %v, not %s", name, ids(got), c.want)
		}
	}

	// The account has more than one window has, and these two are among its oldest.
	got := searchWith(t, map[string]any{"text": "the marmalade on the top shelf", "filters": map[string]any{"since": "2025-01-01T00:00:00Z"}})
	if !slices.Contains(ids(got), older) {
		t.Error("a search of a long time doesn't find the message")
	}
	if got.CompleteBackTo != nil {
		t.Logf("it looked at all back to %s", got.CompleteBackTo.Format(time.DateOnly))
	}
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
