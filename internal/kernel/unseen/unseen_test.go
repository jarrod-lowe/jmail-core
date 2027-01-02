package unseen

import (
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

func TestWithAndWithout(t *testing.T) {
	some := Numbers{{2, 4}, {8, 8}}
	for name, c := range map[string]struct{ got, want Numbers }{
		"the first of all":       {Numbers(nil).With(3), Numbers{{3, 3}}},
		"one that is there":      {some.With(3), some},
		"before":                 {some.With(1), Numbers{{1, 4}, {8, 8}}},
		"after":                  {some.With(5), Numbers{{2, 5}, {8, 8}}},
		"between, on its own":    {some.With(6), Numbers{{2, 4}, {6, 6}, {8, 8}}},
		"what joins two":         {Numbers{{1, 1}, {3, 3}}.With(2), Numbers{{1, 3}}},
		"the last":               {some.With(10), Numbers{{2, 4}, {8, 8}, {10, 10}}},
		"without all":            {some.Without(1, 8), nil},
		"without none":           {some.Without(1, 0), some},
		"without what isn't":     {some.Without(5, 7), some},
		"without the start":      {some.Without(1, 3), Numbers{{4, 4}, {8, 8}}},
		"without the end":        {some.Without(4, 7), Numbers{{2, 3}, {8, 8}}},
		"without one in between": {some.Without(3, 3), Numbers{{2, 2}, {4, 4}, {8, 8}}},
	} {
		if !slices.Equal(c.got, c.want) {
			t.Errorf("%s: it is %v, not %v", name, c.got, c.want)
		}
	}
	if !slices.Equal(some, Numbers{{2, 4}, {8, 8}}) {
		t.Errorf("the numbers themselves changed, to %v", some)
	}
}

// After random changes it has the same numbers as a plain list of them, in as few ranges as there can be.
func TestRandomChanges(t *testing.T) {
	seed := rand.Uint64()
	random := rand.New(rand.NewPCG(seed, 0))
	var n Numbers
	want := map[int64]bool{}
	for range 5000 {
		from := 1 + random.Int64N(40)
		if random.IntN(3) == 0 {
			to := from + random.Int64N(8)
			n = n.Without(from, to)
			for one := from; one <= to; one++ {
				delete(want, one)
			}
		} else {
			n = n.With(from)
			want[from] = true
		}
		for one := range int64(50) {
			if n.Has(one) != want[one] {
				t.Fatalf("seed %d: whether %v has %d is %t", seed, n, one, n.Has(one))
			}
		}
		for i := 1; i < len(n); i++ {
			if n[i].From <= n[i-1].To+1 {
				t.Fatalf("seed %d: %v has more ranges than it needs", seed, n)
			}
		}
	}
}

func flag(is bool) types.AttributeValue { return &types.AttributeValueMemberBOOL{Value: is} }

func TestARowKeepsTheNumbers(t *testing.T) {
	row := rows.Item{"seen": flag(true), "arrived": rows.Number(9)}
	want := Numbers{{2, 4}, {8, 8}}
	want.Save(row)
	if got := Of(row); !slices.Equal(got, want) || !reflect.DeepEqual(row["seen"], flag(false)) {
		t.Errorf("the row has %v, and seen is %v", got, row["seen"])
	}
	Numbers(nil).Save(row)
	if got := Of(row); got != nil || !reflect.DeepEqual(row["seen"], flag(true)) || len(row) != 2 {
		t.Errorf("a thread that is seen has %v, and its row %v", got, row)
	}
}

// A thread from before step 5.6 is unseen because of the last message that came in. So is one that an older version of core
// marked since.
func TestARowWithNoNumbers(t *testing.T) {
	left := rows.Item{}
	Numbers{{1, 2}}.Save(left)
	empty := &types.AttributeValueMemberL{Value: []types.AttributeValue{}}
	for name, c := range map[string]struct {
		row   rows.Item
		want  Numbers
		isOld bool
	}{
		"unseen":                      {rows.Item{"seen": flag(false), "arrived": rows.Number(3), "count": rows.Number(5)}, Numbers{{3, 3}}, true},
		"unseen, with an empty list":  {rows.Item{"seen": flag(false), "arrived": rows.Number(3), numbers: empty}, Numbers{{3, 3}}, true},
		"unseen, before step 5.4":     {rows.Item{"seen": flag(false), "count": rows.Number(5)}, Numbers{{5, 5}}, true},
		"seen":                        {rows.Item{"seen": flag(true), "arrived": rows.Number(3)}, nil, false},
		"seen, with what was left":    {rows.Item{"seen": flag(true), "arrived": rows.Number(3), numbers: left[numbers]}, nil, false},
		"unseen, with numbers":        {rows.Item{"seen": flag(false), "arrived": rows.Number(3), numbers: left[numbers]}, Numbers{{1, 2}}, false},
		"one that doesn't say":        {rows.Item{"arrived": rows.Number(3), numbers: left[numbers]}, nil, false},
		"a new one, which has no row": {nil, nil, false},
	} {
		if got := Of(c.row); !slices.Equal(got, c.want) || IsOld(c.row) != c.isOld {
			t.Errorf("%s: it is %v, and whether it is old is %t", name, got, IsOld(c.row))
		}
	}
}

func TestIs(t *testing.T) {
	thread := rows.Item{"lastIn": rows.Text("3#c"), "arrived": rows.Number(6)}
	Numbers{{4, 4}, {6, 6}}.Save(thread)
	for name, c := range map[string]struct {
		position string
		number   int64
		want     bool
	}{
		"one that is unseen":                         {"1#a", 4, true},
		"one that is seen":                           {"1#a", 5, false},
		"one with no number":                         {"1#a", 0, false},
		"the last to come, if it has no number":      {"3#c", 0, true},
		"one that came since the thread's row did":   {"9#z", 7, true},
		"the last to come, if its number is another": {"3#c", 5, false},
	} {
		if got := Is(thread, c.position, c.number); got != c.want {
			t.Errorf("%s: unseen is %t", name, got)
		}
	}
}
