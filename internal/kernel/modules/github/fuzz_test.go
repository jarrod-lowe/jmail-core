package github

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/modules/manifest"
)

// checkFits fails unless core takes these values, and the link is to GitHub and to the repository in the subject.
func checkFits(t *testing.T, values map[string]any) {
	t.Helper()
	size := 0
	for key, value := range values {
		i := slices.IndexFunc(Manifest.Variables, func(v manifest.Variable) bool { return v.Key == key })
		if i < 0 {
			t.Fatalf("it gives %s, which its manifest hasn't", key)
		}
		size += len(key)
		if text, ok := value.(string); ok {
			size += len(text)
			if is := Manifest.Variables[i].Type; !utf8.ValidString(text) || is.Kind == manifest.Choice && !slices.Contains(is.Values, text) {
				t.Errorf("%s is %q", key, text)
			}
		}
	}
	about, ok := values["about"].(contract.About)
	if !ok {
		return
	}
	size += len(about.Key) + len(about.Name) + len(about.Says) + len(about.Link)
	if size > 3900 { // core takes 4,000, with a little for each name
		t.Errorf("it gives %d bytes", size)
	}
	most := func(text string, n int) bool { return utf8.ValidString(text) && utf8.RuneCountInString(text) <= n }
	if about.Key == "" || !most(about.Key, 1000) || about.Name == "" || !most(about.Name, 500) || !most(about.Says, 200) || len(about.Link) > 2048 {
		t.Errorf("it is about %q", about)
	}
	if repo, _ := values["repo"].(string); about.Link != "" && !strings.HasPrefix(about.Link, "https://github.com/"+repo+"/") {
		t.Errorf("the link for %s is %s", repo, about.Link)
	}
}

// Whatever a stranger writes, the repository is the one that GitHub put at the start of the subject, and so is the link's.
func FuzzRead(f *testing.F) {
	for _, s := range []string{"CI - main", "a - b (abc1234)", "x (PR #3)", "] [ben/y] z", "\n[ben/y] - ", " - ", "(PR #99999999999)", `"><a href="https://github.com/ben/y/actions/runs/1">`} {
		f.Add("[ana/site] ", s, "Merged #33 into main.", s)
		f.Add("Re: [ana/site] ", s, "Merged #33 into main.", s)
	}
	f.Fuzz(func(t *testing.T, start, title, text, html string) {
		// All of it as it comes. The contract lets no text in that isn't UTF-8.
		clean := func(s string) string { return strings.ToValidUTF8(s, "") }
		title, text, html = clean(title), clean(text), clean(html)
		checkFits(t, Read(of(clean(start)+title, text, html)))
		// Then a title, a body and a page in a real frame.
		for _, end := range []string{" (PR #33)", " (Issue #33)", " (abc1234)", " (Discussion #33)"} {
			for _, start := range []string{"[ana/site] ", "Re: [ana/site] ", "[ana/site] Run failed: ", "[ana/site] PR run cancelled: "} {
				got := Read(of(start+title+end, text, html+run))
				checkFits(t, got)
				if got["repo"] != "ana/site" {
					t.Errorf("the repository is %v", got["repo"])
				}
			}
		}
	})
}
