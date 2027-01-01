package labels

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestThePlaces(t *testing.T) {
	var all, byHand []string
	seen := map[string]bool{}
	for _, l := range BuiltIn {
		if l.ID == "" || seen[l.ID] {
			t.Errorf("there are two of %q", l.ID)
		}
		seen[l.ID] = true
		if !Is(l.ID) {
			t.Errorf("there is no %q", l.ID)
		}
		if IsPlace(l.ID) {
			all = append(all, l.ID)
		}
		if IsPlaceByHand(l.ID) {
			byHand = append(byHand, l.ID)
		}
	}
	if want := []string{"inbox", "now", "listen", "desk", "think", "day", "archive", "trash", "spam"}; !slices.Equal(all, want) {
		t.Errorf("the places are %q", all)
	}
	if want := []string{"inbox", "now", "listen", "desk", "think", "archive", "trash", "spam"}; !slices.Equal(byHand, want) {
		t.Errorf("the places by hand are %q", byHand)
	}
	if places := Places(); !slices.EqualFunc(places, all, func(l Label, id string) bool { return l.ID == id }) {
		t.Errorf("Places gives %+v", places)
	}
	for _, l := range Places() {
		if l.Icon == "" {
			t.Errorf("%s has no icon", l.ID)
		}
	}
	for _, id := range []string{"", "nowhere"} {
		if Is(id) {
			t.Errorf("%q is a label", id)
		}
	}
	for _, id := range []string{All, Unread, "", "nowhere"} {
		if IsPlace(id) || IsPlaceByHand(id) {
			t.Errorf("%q is a place", id)
		}
	}
	for _, id := range []string{Inbox, Trash, Spam, All, Unread} {
		if !seen[id] {
			t.Errorf("the file doesn't have %s, which the code names", id)
		}
	}
}

func TestTimers(t *testing.T) {
	var need, after []string
	for _, l := range BuiltIn {
		if NeedsTimer(l.ID) {
			need = append(need, l.ID)
		}
		if l.AfterTimer {
			after = append(after, l.ID)
		}
	}
	if !slices.Equal(need, []string{"day"}) || NeedsTimer("nowhere") {
		t.Errorf("%q need a timer", need)
	}
	if !slices.Equal(after, []string{"now"}) || AfterTimer() != "now" || !IsPlace(AfterTimer()) {
		t.Errorf("threads go to %q after a timer", after)
	}
}

func TestWhatIsPutOnByHand(t *testing.T) {
	for _, l := range BuiltIn {
		if IsByHand(l.ID) != (l.ID == "flagged") || l.ByHand && l.Set != "" {
			t.Errorf("whether %s is put on by hand is wrong", l.ID)
		}
	}
	if IsByHand("nowhere") {
		t.Error("a label that isn't there can be put on")
	}
}

func TestCounted(t *testing.T) {
	if want := []string{"inbox", "now", "listen", "desk", "think", "day", "unread"}; !slices.Equal(Counted(), want) {
		t.Errorf("the ones counted are %q", Counted())
	}
}

// A place that core treats like any other is only in the data, so that there can be a new one with no change to the code.
func TestTheCodeNamesNoOtherPlace(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	for _, folder := range []string{"internal", "handlers", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, folder), func(path string, _ fs.DirEntry, err error) error {
			if err != nil || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			parsed, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			ast.Inspect(parsed, func(node ast.Node) bool {
				literal, ok := node.(*ast.BasicLit)
				if !ok || literal.Kind != token.STRING {
					return true
				}
				id, _ := strconv.Unquote(literal.Value)
				if IsPlace(id) && id != Inbox && id != Trash && id != Spam {
					t.Errorf("%s names the place %s", path, id)
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
