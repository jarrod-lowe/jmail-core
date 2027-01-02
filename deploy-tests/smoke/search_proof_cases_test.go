package smoke_test

import (
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
	"github.com/jarrod-lowe/jmail-core/internal/users"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

// These are the tests of the proof itself, which need no environment.

func TestProofCases(t *testing.T) {
	trial, own := trialCases(t), meaningCases(t)
	kinds, always, ids, forms := map[string]int{}, map[string]int{}, map[string]bool{}, map[string]int{}
	for _, c := range append(own, trial...) {
		kinds[c.kind]++
		ids[c.message()] = true
		if c.always {
			always[c.kind]++
		}
		if c.kind == "codes" {
			forms[codeForm(c.question)]++
		}
		if c.question == "" || c.text == "" || c.subject == "" || c.from == "" || c.to == "" || !strings.Contains(c.address, "@example.") {
			t.Errorf("%s isn't whole, or has an address that could be real", c.id)
		}
		if c.shared != "" && !c.has(c.shared) {
			t.Errorf("%s doesn't have its own word", c.id)
		}
	}
	if want := map[string]int{"codes": 42, "address": 30, "non_english": 18, "stemming": 10, meaningKind: 30}; !maps.Equal(kinds, want) {
		t.Errorf("the kinds are %v", kinds)
	}
	if want := map[string]int{"codes": 1, "address": 1, "non_english": 1, "stemming": 1, meaningKind: 3}; !maps.Equal(always, want) {
		t.Errorf("each deployment asks %v", always)
	}
	if len(ids) != 130 || len(forms) != 7 {
		t.Errorf("there are %d messages, and %d forms of codes", len(ids), len(forms))
	}
	for _, c := range append(own, trial...) { // storeAll looks for all that it says
		if n := len([]rune(c.subject + " " + c.text)); n > 1000 {
			t.Errorf("%s has %d characters, which is more than a search takes", c.id, n)
		}
	}
}

// Else it would be found by its words.
func TestProofMeaningHasOtherWords(t *testing.T) {
	small := strings.Fields("after been from have into more that their them then they this until were what when where which while with your will")
	words := func(text string) []string {
		all := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) })
		return slices.DeleteFunc(all, func(w string) bool { return len(w) < 4 || slices.Contains(small, w) })
	}
	for _, c := range meaningCases(t) {
		for _, asked := range words(c.question) {
			for _, said := range words(c.from + " " + c.subject + " " + c.text) {
				if n := min(len(asked), len(said), 5); asked[:n] == said[:n] { // or another form of the word
					t.Errorf("%s: %q in the question is like %q in the message", c.id, asked, said)
				}
			}
		}
		if strings.ContainsFunc(c.question, unicode.IsDigit) || strings.ContainsAny(c.question, `"@`) {
			t.Errorf("%s: its question is a lookup", c.id)
		}
	}
}

func TestProofPlaceOf(t *testing.T) {
	type result = struct {
		Thread   listedThread `json:"thread"`
		Messages []string     `json:"messages"`
		FoundBy  []string     `json:"foundBy"`
	}
	one := proofCase{id: "1", kind: "stemming", shared: "invoice", text: "An invoice"}
	two := proofCase{id: "2", kind: "stemming", shared: "invoice", text: "Your Invoice"}
	code := proofCase{id: "3", kind: "codes", text: "B-213"}
	mean := proofCase{id: "4", kind: meaningKind, text: "Made up"}
	all := []proofCase{one, two, code, mean}
	found := func(by string, cases ...proofCase) searchResults {
		var r searchResults
		for _, c := range cases {
			r.Results = append(r.Results, result{Messages: []string{"other", c.message()}, FoundBy: []string{by}})
		}
		return r
	}
	for name, test := range map[string]struct {
		ask  proofCase
		got  searchResults
		want int
	}{
		"nothing":                     {one, searchResults{}, 0},
		"another with the same word":  {one, found("words", code, two), 2},
		"only its own":                {code, found("words", two, one), 0},
		"by meaning, where words are": {code, found("meaning", code), 0},
		"by meaning":                  {mean, found("meaning", one, two, mean), 3},
		"the tenth":                   {mean, found("words", one, one, one, one, one, one, one, one, one, mean), 10},
		"the eleventh":                {mean, found("words", one, one, one, one, one, one, one, one, one, one, mean), 0},
	} {
		if got := placeOf(test.ask, all, test.got); got != test.want {
			t.Errorf("%s: the place is %d, not %d", name, got, test.want)
		}
	}
	want := map[string]proofScore{"stemming": {asked: 2, first: 1, found: 1}, "codes": {asked: 1, found: 1}, meaningKind: {asked: 1}}
	if got := scores(all, []int{1, 0, 4, 0}); !maps.Equal(got, want) {
		t.Errorf("the scores are %v", got)
	}
}

func TestManyMessages(t *testing.T) {
	all := append(manyFillers(), manyNeedles()...)
	ids, days, senders, labelled := map[string]bool{}, map[string]int{}, map[string]int{}, 0
	for _, m := range all {
		ids[m.message()] = true
		days[m.at.Format(time.DateOnly)]++
		senders[m.sender]++
		if m.labelled {
			labelled++
		}
		if m.subject == "" || m.text == "" || m.at.Before(manyStart) {
			t.Errorf("%s isn't whole, or is too old", m.id)
		}
	}
	if len(ids) != len(all) || 2*len(all) <= 3000 || len(days) != manyDays || labelled < 45 || labelled > 60 || senders["busy"] < 500 {
		t.Errorf("of %d messages, %d have their own ID. They are on %d days, %d have the label, and the busiest sender has %d",
			len(all), len(ids), len(days), labelled, senders["busy"])
	}
	last := 0
	for _, m := range all {
		if !m.at.Before(manyStart.AddDate(0, 0, 45)) {
			last++
		}
	}
	if last <= 400 || last > 500 {
		t.Errorf("the last days have %d, which isn't nearly as many as a search names", last)
	}
	most := slices.Max(slices.Collect(maps.Values(days)))
	if most < 150 || most > 250 {
		t.Errorf("the busiest day has %d", most)
	}
}

// The proof with many messages adds a membership that ends by itself, and takes all of that away again. It leaves the account.
func TestManyMembership(t *testing.T) {
	client := dynamodb.NewFromConfig(dynamotest.NewTable(t, dynamotest.Faults{}).Config())
	login := users.Login{Issuer: "https://issuer.example/pool", Subject: "app"}
	user := users.User{ID: madeup.User, Name: madeup.UserName}
	if err := joinMany(t.Context(), client, "main", "app"); err == nil {
		t.Error("it joins without a user")
	}
	before := append(users.Items(login, user, madeup.Account), users.Items(users.Login{Issuer: login.Issuer, Subject: "old"}, user, madeup.Account)[:3]...)
	if err := rows.PutAll(t.Context(), client, "main", before[:5]); err != nil {
		t.Fatal(err)
	}
	if err := rows.PutAll(t.Context(), client, "main", before[5:]); err != nil {
		t.Fatal(err)
	}
	all := func() []rows.Item {
		reply, err := client.Scan(t.Context(), &dynamodb.ScanInput{TableName: new("main")})
		if err != nil {
			t.Fatal(err)
		}
		return reply.Items
	}
	for range 2 { // a run that was killed doesn't leave, and the next one joins again
		if err := joinMany(t.Context(), client, "main", "app"); err != nil {
			t.Fatal(err)
		}
	}
	ending := 0
	for _, row := range all() {
		if row[rows.TTL] != nil {
			ending++
			if !reflect.DeepEqual(row[rows.SK], rows.Text("ACCT#"+manyAccount)) {
				t.Errorf("%v ends", row)
			}
		}
	}
	if n := len(all()); ending != 2 || n != len(before)+2+3 {
		t.Errorf("there are %d rows, and %d of them end", n, ending)
	}
	for range 2 {
		if err := leaveMany(t.Context(), client, "main", "app"); err != nil {
			t.Fatal(err)
		}
	}
	if person, err := users.Find(t.Context(), client, "main", madeup.User); err != nil || !slices.Equal(person.Accounts, []string{madeup.Account}) || len(all()) != len(before)+3 {
		t.Errorf("then there are %d rows, and the user is %+v, with the error %v", len(all()), person, err)
	}
	if err := joinMany(t.Context(), client, "main", "other"); err == nil {
		t.Error("it joins a login that isn't the user's")
	}
}

func TestManyIsOnlyForTest(t *testing.T) {
	if table, err := manyTable("test", deploytest.Dev); err != nil || table != "jmail-core-test-main" {
		t.Errorf("the table is %q, and the error %v", table, err)
	}
	for _, c := range [][2]string{{"prod", deploytest.Prod}, {"prod", deploytest.Dev}, {"test", deploytest.Prod}, {"", deploytest.Dev}, {"other", deploytest.Stage}} {
		if table, err := manyTable(c[0], c[1]); err == nil {
			t.Errorf("for %v it gives %s", c, table)
		}
	}
}
