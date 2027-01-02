package searchindex

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/s3vectors"
	"github.com/aws/aws-sdk-go-v2/service/s3vectors/types"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/chunks"
	"github.com/jarrod-lowe/jmail-core/internal/titantest"
	"github.com/jarrod-lowe/jmail-core/internal/vectortest"
)

func searcher(fake *vectortest.Vectors, language string) Searcher {
	return Searcher{Client: s3vectors.NewFromConfig(fake.Config()), Bucket: "made-up-bucket", Account: "a1", Language: language}
}

// AWS refuses a search of a field that the index doesn't search, and a language that AWS has no rules for has one field less.
func TestASearchLooksInTheFieldsOfTheIndex(t *testing.T) {
	for _, language := range []string{"en", "mi"} {
		fake, _ := put(t, language, message(), 1)
		for _, word := range []string{"00042", "budget", "ann", "quoted"} {
			found, err := searcher(fake, language).ByWords(t.Context(), word, 10, Filter{})
			if len(found) == 1 && found[0].Score > 0 {
				found[0].Score = 0
			}
			if err != nil || !reflect.DeepEqual(found, []Found{{Message: "m1", Words: true}}) {
				t.Errorf("%s: for %s it found %v, with the error %v", language, word, found, err)
			}
		}
		if found, err := searcher(fake, language).ByWords(t.Context(), "nothing", 10, Filter{}); err != nil || len(found) != 0 {
			t.Errorf("%s: it found %v, with the error %v", language, found, err)
		}
	}
}

// Each message is there once, however many of its vectors are found, also if those are on two pages.
func TestASearchOfManyVectors(t *testing.T) {
	fake, _ := put(t, "en", message(), 150)
	found, err := searcher(fake, "en").ByMeaning(t.Context(), titantest.Vector("0"), 300, Filter{})
	if len(found) == 1 && found[0].Distance < 1e-6 && found[0].Distance > -1e-6 { // as near as it can be
		found[0].Distance = 0
	}
	if err != nil || !reflect.DeepEqual(found, []Found{{Message: "m1", Meaning: true}}) || fake.Asked("QueryVectors") != 2 {
		t.Errorf("it found %v with %d requests, and the error %v", found, fake.Asked("QueryVectors"), err)
	}
	found, err = searcher(fake, "en").ByBoth(t.Context(), "invoice", titantest.Vector("0"), 50, Filter{})
	if err != nil || !reflect.DeepEqual(found, []Found{{Message: "m1", Words: true, Meaning: true}}) || fake.Asked("QueryVectors") != 3 {
		t.Errorf("it found %v with %d requests, and the error %v", found, fake.Asked("QueryVectors"), err)
	}
}

func TestTheLongestText(t *testing.T) {
	fake, _ := put(t, "en", message(), 1)
	if _, err := searcher(fake, "en").ByWords(t.Context(), strings.Repeat("ā", 1024), 10, Filter{}); err != nil {
		t.Error(err)
	}
}

func TestASearchThatAWSRefuses(t *testing.T) {
	fake, _ := put(t, "en", message(), 1)
	fake.Refuse = func(vectortest.Request) string { return "AccessDeniedException" }
	_, err := searcher(fake, "en").ByWords(t.Context(), "private", 10, Filter{})
	if err == nil || fmt.Sprint(err) != "search an index: AWS answered AccessDeniedException" {
		t.Errorf("the error is %v", err)
	}
}

func TestASearchWithoutAnIndex(t *testing.T) {
	if found, err := searcher(vectortest.New(t), "en").ByWords(t.Context(), "a", 10, Filter{}); err != nil || found != nil {
		t.Errorf("it found %v, with the error %v", found, err)
	}
}

// The best score is first, so that the results of several searches can be merged.
func TestScores(t *testing.T) {
	fake, _ := put(t, "en", message(), 1)
	other := message()
	other.ID, other.Text = "m2", "the budget and the quoted invoice"
	s := searcher(fake, "en")
	if err := Put(t.Context(), s.Client, s.Bucket, "a1", "en", other, []chunks.Chunk{{Key: "0"}}, [][]float32{titantest.Vector("0")}); err != nil {
		t.Fatal(err)
	}
	found, err := s.ByWords(t.Context(), "the budget and the quoted invoice", 10, Filter{})
	if err != nil || len(found) != 2 || found[0].Message != "m2" || found[0].Score <= found[1].Score || found[1].Score <= 0 {
		t.Errorf("it found %+v, with the error %v", found, err)
	}
	// It is the sum over the fields that have a word.
	if got := scoreOf([]types.Bm25Score{{Score: new(float32(1.5))}, {Score: new(float32(2))}}); got != 3.5 {
		t.Errorf("the score is %v", got)
	}
}
