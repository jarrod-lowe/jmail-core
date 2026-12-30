package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	calls "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// link asks for files, each as a message and a file.
func link(t *testing.T, caller limits.Limits, account string, files ...[2]string) apitest.Reply {
	t.Helper()
	wanted := calls.WantedFiles{Files: []calls.WantedFile{}}
	for _, f := range files {
		wanted.Files = append(wanted.Files, calls.WantedFile{Message: f[0], File: f[1]})
	}
	body, err := json.Marshal(wanted)
	if err != nil {
		t.Fatal(err)
	}
	reply := sendBody(t, caller, postLinks, map[string]string{"acct": account}, "", string(body), claims())
	apitest.Check(t, "linkFiles", reply)
	return reply
}

func TestLinkFiles(t *testing.T) {
	w := threadstest.New(t, "a1")
	message := w.Store(saying("Hello", ""), nil).MessageID
	reply := link(t, newReader(t, w), "a1", [2]string{message, "raw"}, [2]string{message, "p1"}, [2]string{madeUpThread, "raw"})
	if reply.Status != http.StatusOK || reply.CacheControl != "no-store" {
		t.Fatalf("the status is %d, and nothing may keep the reply: %q", reply.Status, reply.CacheControl)
	}
	var got calls.FileLinks
	if err := json.Unmarshal([]byte(reply.Body), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Files) != 3 || got.ExpiresAt.IsZero() {
		t.Fatalf("there are %d results", len(got.Files))
	}
	if f := got.Files[0]; f.Url == nil || f.Problem != nil || f.Message != message || f.File != "raw" {
		t.Error("the file that is there has no link")
	}
	for _, f := range got.Files[1:] {
		if f.Url != nil || f.Problem == nil || *f.Problem != calls.FileLinkProblemNotFound {
			t.Errorf("a file that isn't there: %+v", f)
		}
	}
}

func TestLinkFilesTakesFiftyAtMost(t *testing.T) {
	caller := newReader(t, threadstest.New(t, "a1"))
	for count, status := range map[int]int{0: http.StatusBadRequest, 50: http.StatusOK, 51: http.StatusBadRequest} {
		files := make([][2]string, count)
		for i := range files {
			files[i] = [2]string{strings.Repeat("a", 24) + string(rune('a'+i/26)) + string(rune('a'+i%26)), "raw"}
		}
		if reply := link(t, caller, "a1", files...); reply.Status != status {
			t.Errorf("of %d files, the status is %d, not %d", count, reply.Status, status)
		}
	}
}

// Neither ID can lead out of the message's own folder.
func TestLinkFilesRefusesWhatIsNoID(t *testing.T) {
	caller := newReader(t, threadstest.New(t, "a1"))
	for _, f := range [][2]string{{madeUpThread, "../raw"}, {madeUpThread, ""}, {madeUpThread, ".envelope-0"}, {"../../a2/x", "raw"}} {
		if reply := link(t, caller, "a1", f); reply.Status != http.StatusBadRequest || strings.Contains(reply.Body, "raw") {
			t.Errorf("%q: the reply is %d %s", f, reply.Status, reply.Body)
		}
	}
}

func TestLinkFilesOfAnotherAccount(t *testing.T) {
	w := threadstest.New(t, "a1")
	message := w.Store(saying("Hello", ""), nil).MessageID
	if reply := link(t, newReader(t, w), "a2", [2]string{message, "raw"}); reply.Status != http.StatusNotFound || reply.Body != `{"error":{"kind":"notFound"}}` {
		t.Errorf("the reply is %d %s", reply.Status, reply.Body)
	}
}

func TestLinkFilesFailsIfTheRowsCannotBeRead(t *testing.T) {
	w := threadstest.New(t, "a1")
	caller := &reader{&member{t: t, accounts: []string{"a1"}}, w}
	w.Config.BaseEndpoint = new("http://127.0.0.1:1") // where nothing answers
	if reply := link(t, caller, "a1", [2]string{madeUpThread, "raw"}); reply.Status != http.StatusInternalServerError {
		t.Errorf("the status is %d, not 500", reply.Status)
	}
}
