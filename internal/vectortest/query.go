package vectortest

import (
	"cmp"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// What AWS takes and gives for a search, as the search trial found.
const (
	maxTopK     = 10_000
	maxTexts    = 10
	maxQuery    = 1024 // characters
	pageOfFound = 100
)

// found is a vector that a search finds.
type found struct {
	key      string
	matched  []string // the fields that have a word of the query
	near     bool     // whether it is among the nearest
	distance float64
	fused    float64
}

// query searches an index as AWS does, but for the details of its order. A word is found only as it is written, whatever the
// language of the field, and the more words of the query a vector has, the better it is.
func (v *Vectors) query(w http.ResponseWriter, r Request, index Object) {
	var asked struct {
		TopK        int
		NextToken   string
		QueryVector struct {
			Float32 []float32 `json:"float32"`
		}
		QueryTexts     []struct{ MetadataKey, Text string }
		ReturnScores   bool
		ReturnDistance bool
		Filter         any
	}
	if !again(r.Body, &asked) || !searchable(index, len(asked.QueryTexts), func(i int) (string, string) {
		return asked.QueryTexts[i].MetadataKey, asked.QueryTexts[i].Text
	}) || asked.TopK < 1 || asked.TopK > maxTopK || len(asked.QueryTexts) == 0 && asked.QueryVector.Float32 == nil ||
		asked.QueryVector.Float32 != nil && len(asked.QueryVector.Float32) != 1024 {
		refuse(w, "ValidationException")
		return
	}
	stored := v.stored[r.Index()]
	if asked.Filter != nil {
		fits, conditions, ok := filterOf(asked.Filter)
		if !ok || conditions > maxConstraints {
			refuse(w, "ValidationException")
			return
		}
		stored = maps.Clone(stored)
		maps.DeleteFunc(stored, func(_ string, vector Vector) bool { return !fits(vector.Metadata) })
	}
	all := map[string]*found{}
	rank := func(list []*found) {
		for i, f := range list {
			if all[f.key] == nil {
				all[f.key] = f
			} else {
				all[f.key].matched = append(all[f.key].matched, f.matched...)
			}
			all[f.key].fused += 1 / float64(60+i+1)
		}
	}
	if asked.QueryVector.Float32 != nil {
		near := nearest(stored, asked.QueryVector.Float32)
		if asked.Filter != nil && len(near) > maxWithFilter {
			near = near[1:] // AWS loses some, and doesn't say so. To lose the best is the worst that it can do
		}
		rank(first(asked.TopK, near))
	}
	if len(asked.QueryTexts) > 0 {
		byWords := map[string]*found{}
		count := map[string]int{}
		for key, vector := range stored {
			for _, one := range asked.QueryTexts {
				text, _ := vector.Metadata[one.MetadataKey].(string)
				if n := common(one.Text, text); n > 0 {
					if byWords[key] == nil {
						byWords[key] = &found{key: key}
					}
					byWords[key].matched = append(byWords[key].matched, one.MetadataKey)
					count[key] += n
				}
			}
		}
		rank(first(asked.TopK, slices.SortedFunc(maps.Values(byWords), func(a, b *found) int {
			return cmp.Or(cmp.Compare(count[b.key], count[a.key]), cmp.Compare(a.key, b.key))
		})))
	}
	list := first(asked.TopK, slices.SortedFunc(maps.Values(all), func(a, b *found) int {
		return cmp.Or(cmp.Compare(b.fused, a.fused), cmp.Compare(a.key, b.key))
	}))
	from, _ := strconv.Atoi(asked.NextToken)
	page := Object{"distanceMetric": "cosine"}
	if from+pageOfFound < len(list) {
		page["nextToken"] = strconv.Itoa(from + pageOfFound)
	}
	vectors := []any{}
	for _, f := range first(pageOfFound, list[min(from, len(list)):]) {
		one := Object{"key": f.key}
		if asked.ReturnDistance && f.near {
			one["distance"] = f.distance
		}
		if asked.ReturnScores && len(asked.QueryTexts) > 0 {
			scores := Object{}
			if f.near {
				scores["vectorDistance"] = f.distance
			}
			var bm25 []any
			for _, field := range f.matched {
				bm25 = append(bm25, Object{"metadataKey": field, "score": 1})
			}
			if bm25 != nil {
				scores["bm25Scores"] = bm25
			}
			one["scores"] = scores
		}
		vectors = append(vectors, one)
	}
	page["vectors"] = vectors
	reply(w, page)
}

// searchable says whether AWS would take the texts of a query, each for a field of its own that the index searches.
func searchable(index Object, n int, text func(int) (field, text string)) bool {
	settings, _ := index["metadataConfiguration"].(Object)
	fields, _ := settings["textSearchConfigurations"].([]any)
	had := map[string]bool{}
	for i := range n {
		name, said := text(i)
		if had[name] || said == "" || utf8.RuneCountInString(said) > maxQuery || !slices.ContainsFunc(fields, func(f any) bool {
			one, _ := f.(Object)
			return one["metadataKey"] == name
		}) {
			return false
		}
		had[name] = true
	}
	return n <= maxTexts
}

// nearest gives all of these vectors, the nearest first.
func nearest(stored map[string]Vector, to []float32) []*found {
	var all []*found
	for key, vector := range stored {
		distance := 1.0
		for i, x := range vector.Data { // both have the length 1
			distance -= float64(x) * float64(to[i])
		}
		all = append(all, &found{key: key, near: true, distance: distance})
	}
	slices.SortFunc(all, func(a, b *found) int { return cmp.Or(cmp.Compare(a.distance, b.distance), cmp.Compare(a.key, b.key)) })
	return all
}

// common is how many words of a query a text has.
func common(query, text string) (n int) {
	words := func(text string) []string {
		return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	}
	has := words(text)
	for _, word := range words(query) {
		if slices.Contains(has, word) {
			n++
		}
	}
	return n
}

func first[T any](n int, list []T) []T { return list[:min(n, len(list))] }
