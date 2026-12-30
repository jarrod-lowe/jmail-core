package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	calls "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
)

// contentOf stores a message that says this, and gives what the call says of it.
func contentOf(t *testing.T, content contract.Content) calls.Body {
	t.Helper()
	w := threadstest.New(t, "a1")
	stored := w.Store(content, nil)
	version := threadOf(t, w, stored.ThreadID, "").Messages[0].Content.Version
	reply := sendTo(t, newReader(t, w), getContent, map[string]string{"acct": "a1", "message": stored.MessageID, "version": version}, "", claims())
	apitest.Check(t, "getContent", reply)
	if reply.Status != http.StatusOK || reply.CacheControl != "no-store" {
		t.Fatalf("the status is %d, and nothing may keep the reply: %q", reply.Status, reply.CacheControl)
	}
	if size := sentSize(t, reply.Body); size > 6_291_556 {
		t.Errorf("AWS gets %d bytes, and takes 6 MB", size)
	}
	if strings.Contains(reply.Body, "for core") {
		t.Error("it has the text that is for core")
	}
	var got calls.Body
	if err := json.Unmarshal([]byte(reply.Body), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestGetContent(t *testing.T) {
	content := saying("Hello", "<p>Hello</p>")
	if got := contentOf(t, content); got.Text != "Hello" || *got.Html != "<p>Hello</p>" || got.Detail != nil || got.Cut != nil {
		t.Errorf("the body is %+v", got)
	}
}

// Each of these is as long as the contract allows, or nearly, and made of what takes the most room in a reply.
func TestGetContentOfTheLongest(t *testing.T) {
	const most = 990_000
	detail, err := json.Marshal(map[string]string{"a": strings.Repeat("x", most)})
	if err != nil {
		t.Fatal(err)
	}
	withDetail := saying("Hello", "")
	withDetail.Detail, withDetail.DetailSchema = []byte(strings.ReplaceAll(string(detail), "x", "<")), "madeup/1"
	for name, tc := range map[string]struct {
		content contract.Content
		cut     bool
	}{
		"ordinary HTML":        {saying("Hello", strings.Repeat(`<td class="a"><a href="https://madeup.example/?a=1&amp;b=2">Hi</a></td>`, most/75)), false},
		"only short tags":      {saying("Hello", strings.Repeat("<i>", most/3)), false},
		"only <, in HTML":      {saying("Hello", strings.Repeat("<", most)), true},
		"only <, in text":      {saying(strings.Repeat("é<", most/3), ""), false},
		"only & in text":       {saying("é"+strings.Repeat("&", most), ""), true},
		"only quotes":          {saying(strings.Repeat(`"`, most/2), ""), false},
		"only < in the detail": {withDetail, true},
	} {
		t.Run(name, func(t *testing.T) {
			got := contentOf(t, tc.content)
			if (got.Cut != nil) != tc.cut {
				t.Fatalf("it is cut: %v", !tc.cut)
			}
			if !strings.HasPrefix(tc.content.Display.Text, got.Text) || got.Text == "" || !utf8.ValidString(got.Text) {
				t.Error("the text isn't how the message starts")
			}
		})
	}
}

func TestGetContentThatIsNotThere(t *testing.T) {
	w := threadstest.New(t, "a1")
	stored := w.Store(saying("Hello", ""), nil)
	version := threadOf(t, w, stored.ThreadID, "").Messages[0].Content.Version
	for name, path := range map[string]map[string]string{
		"no such message": {"acct": "a1", "message": madeUpThread, "version": version},
		"another version": {"acct": "a1", "message": stored.MessageID, "version": strings.Repeat("0", 64)},
		"another account": {"acct": "a2", "message": stored.MessageID, "version": version},
	} {
		reply := sendTo(t, newReader(t, w), getContent, path, "", claims())
		if reply.Status != http.StatusNotFound || reply.Body != `{"error":{"kind":"notFound"}}` {
			t.Errorf("%s: the reply is %d %s", name, reply.Status, reply.Body)
		}
		apitest.Check(t, "getContent", reply)
	}
}
