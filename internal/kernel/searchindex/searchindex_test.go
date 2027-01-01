package searchindex

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/s3vectors"
	"github.com/jarrod-lowe/jmail-core/internal/vectortest"
)

func ensure(t *testing.T, fake *vectortest.Vectors, language string) (bool, error) {
	t.Helper()
	index, err := Ensure(t.Context(), s3vectors.NewFromConfig(fake.Config()), "made-up-bucket", "a1", language)
	if err != nil && strings.Contains(err.Error(), "secret") {
		t.Errorf("the error has what AWS said: %v", err)
	}
	return index.New, err
}

// An index can't be changed once it is made, so this has all that AWS is asked for.
func TestAnIndexIsMadeOnce(t *testing.T) {
	fake := vectortest.New(t)
	if made, err := ensure(t, fake, "en-NZ"); err != nil || !made {
		t.Fatalf("it made one: %v, with the error %v", made, err)
	}
	want := vectortest.Object{
		"vectorBucketName": "made-up-bucket", "indexName": "a1-v1", "dataType": "float32", "dimension": 1024.0, "distanceMetric": "cosine",
		"metadataConfiguration": vectortest.Object{
			"nonFilterableMetadataKeys": []any{"body", "body_exact", "codes", "from_display", "joined_words"},
			"textSearchConfigurations": []any{
				vectortest.Object{"metadataKey": "subject", "language": "en"},
				vectortest.Object{"metadataKey": "body", "language": "en"},
				vectortest.Object{"metadataKey": "body_exact"},
				vectortest.Object{"metadataKey": "codes"},
				vectortest.Object{"metadataKey": "from_display"},
				vectortest.Object{"metadataKey": "joined_words"},
			},
		},
	}
	for _, r := range fake.Requests() {
		if r.Operation == "CreateIndex" && !reflect.DeepEqual(r.Body, want) {
			t.Errorf("it asked for %v", r.Body)
		}
	}
	if made, err := ensure(t, fake, "en-NZ"); err != nil || made {
		t.Errorf("a second time it made one: %v, with the error %v", made, err)
	}
	if n := fake.Asked("CreateIndex"); n != 1 {
		t.Errorf("it asked for %d", n)
	}
}

func TestTheLanguageIsTheAccounts(t *testing.T) {
	for tag, want := range map[string]string{"de": "de", "EN": "en", "zh-Hant-TW": "zh", "mi": "", "ja-JP": "ja", "eng": "", "": ""} {
		var subject, body string
		hasBody := false
		for _, f := range textFields(tag) {
			switch *f.MetadataKey {
			case Subject:
				subject = string(f.Language)
			case Body:
				body, hasBody = string(f.Language), true
			default:
				if f.Language != "" {
					t.Errorf("%q: %s has the language %s", tag, *f.MetadataKey, f.Language)
				}
			}
		}
		// Without rules for the language, the body would be the same as the exact one.
		if subject != want || body != want || hasBody != (want != "") {
			t.Errorf("%q: the subject has %q, and the body %q", tag, subject, body)
		}
	}
}

// So that whoever marked what is in an index can tell that it is another one now.
func TestAnIndexThatIsMadeAgainHasAnotherTime(t *testing.T) {
	fake := vectortest.New(t)
	client := s3vectors.NewFromConfig(fake.Config())
	var times []time.Time
	for i := range 3 {
		if i == 2 {
			fake.Delete("a1-v1")
		}
		index, err := Ensure(t.Context(), client, "made-up-bucket", "a1", "en")
		if err != nil {
			t.Fatal(err)
		}
		times = append(times, index.MadeAt)
	}
	if !times[0].Equal(times[1]) || times[0].Equal(times[2]) {
		t.Errorf("the times are %v", times)
	}
}

func TestAnIndexForALanguageWithNoRules(t *testing.T) {
	fake := vectortest.New(t)
	for range 2 {
		if _, err := ensure(t, fake, "mi"); err != nil {
			t.Fatal(err)
		}
	}
}

// Two messages can come at once.
func TestAnotherMakesTheIndexFirst(t *testing.T) {
	fake := vectortest.New(t)
	fake.Before = func(r vectortest.Request) {
		if r.Operation == "CreateIndex" && len(fake.Names()) == 0 {
			fake.Make("a1-v1", withFields(textJSON("en")...))
		}
	}
	if made, err := ensure(t, fake, "en"); err != nil || made {
		t.Errorf("it made one: %v, with the error %v", made, err)
	}
}

// textJSON is how GetIndex gives the fields of an index that is still being built, and not in the order of ours.
func textJSON(language string) []any {
	var fields []any
	for _, f := range textFields(language) {
		field := vectortest.Object{"metadataKey": *f.MetadataKey, "status": "BUILDING"}
		if f.Language != "" {
			field["language"] = string(f.Language)
		}
		fields = append(fields, field)
	}
	slices.Reverse(fields)
	return fields
}

func withFields(fields ...any) vectortest.Object {
	return vectortest.Object{"metadataConfiguration": vectortest.Object{
		"nonFilterableMetadataKeys": []any{"joined_words", "body", "body_exact", "codes", "from_display"},
		"textSearchConfigurations":  fields,
	}}
}

func TestAnIndexThatIsWrong(t *testing.T) {
	good := textJSON("en")
	classic := withFields(good...)
	classic["indexMode"] = "CLASSIC"
	short := withFields(good...)
	short["dimension"] = 512
	filterable := withFields(good...)
	filterable["metadataConfiguration"].(vectortest.Object)["nonFilterableMetadataKeys"] = []any{"body"}
	for name, settings := range map[string]vectortest.Object{
		"not ENHANCED":                  classic,
		"another length":                short,
		"a field that can be a filter":  filterable,
		"without a field":               withFields(good[1:]...),
		"with one more":                 withFields(append(slices.Clone(good), vectortest.Object{"metadataKey": "secret"})...),
		"with the language of another":  withFields(textJSON("de")...),
		"with nothing about its fields": {},
	} {
		fake := vectortest.New(t)
		fake.Make("a1-v1", settings)
		if _, err := ensure(t, fake, "en"); err == nil {
			t.Errorf("%s: there is no error", name)
		}
	}
	fake := vectortest.New(t)
	fake.Make("a1-v1", withFields(good...))
	if _, err := ensure(t, fake, "en"); err != nil {
		t.Errorf("one that is right gives %v", err)
	}
}

// AWS has no setting for it, so a new index is looked at too.
func TestANewIndexThatIsNotEnhanced(t *testing.T) {
	fake := vectortest.New(t)
	fake.Mode = "CLASSIC"
	if _, err := ensure(t, fake, "en"); err == nil {
		t.Error("there is no error")
	}
}

func TestAWSRefuses(t *testing.T) {
	for _, operation := range []string{"GetIndex", "CreateIndex"} {
		fake := vectortest.New(t)
		fake.Refuse = func(r vectortest.Request) string {
			if r.Operation == operation {
				return "AccessDeniedException"
			}
			return ""
		}
		if _, err := ensure(t, fake, "en"); err == nil || !strings.Contains(err.Error(), "AccessDeniedException") {
			t.Errorf("%s: the error is %v", operation, err)
		}
	}
}

func TestTrySearch(t *testing.T) {
	fake := vectortest.New(t)
	client := s3vectors.NewFromConfig(fake.Config())
	for _, when := range []string{"without an index", "with one"} {
		if err := TrySearch(t.Context(), client, "made-up-bucket", "a1"); err != nil {
			t.Errorf("%s: the error is %v", when, err)
		}
		fake.Make("a1-v1", nil)
	}
	for _, r := range fake.Requests() {
		if r.Operation != "QueryVectors" || r.Index() != "a1-v1" || r.Body["returnMetadata"] != true {
			t.Errorf("it asked %s of %s", r.Operation, r.Index())
		}
	}
	fake.Refuse = func(vectortest.Request) string { return "AccessDeniedException" }
	if err := TrySearch(t.Context(), client, "made-up-bucket", "a1"); err == nil {
		t.Error("there is no error when AWS refuses")
	}
}
