// These are the tests of linkFiles, a call of the API core, and of the links that it gives. The pipeline runs them against
// each environment after it has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// Each run leaves a small message in a made-up account, as nothing may delete it yet.
package smoke_test

import (
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

type fileLinks struct {
	Files []struct {
		Message, File, URL, Problem string
	} `json:"files"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// linkFiles asks for files of one message.
func linkFiles(t *testing.T, account, message string, files ...string) *deploytest.Reply {
	t.Helper()
	wanted := make([]map[string]any, len(files))
	for i, f := range files {
		wanted[i] = map[string]any{"message": message, "file": f}
	}
	reply := loggedIn(t).LinkFiles(smoke.CoreLinkFilesRequest{Acct: account, Body: map[string]any{"files": wanted}})
	reply.Answered()
	fits(t, "linkFiles", reply)
	return reply
}

// The link gives exactly the file that was stored. It is never shown, as anyone can read the pipeline's log.
func TestCoreLinkFilesDownloadsAFile(t *testing.T) {
	stored := storeMessage(t)
	reply := linkFiles(t, madeup.Account, stored.MessageID, "raw", "nosuchfile", "content")
	if reply.Status != http.StatusOK {
		t.Fatalf("the status is %d, not 200", reply.Status)
	}
	var got fileLinks
	reply.JSON(&got)
	if len(got.Files) != 3 || !got.ExpiresAt.After(time.Now()) {
		t.Fatal("there aren't three results, with a time to come")
	}
	for _, f := range got.Files[1:] {
		if f.URL != "" || f.Problem != "notFound" {
			t.Errorf("%s: there is a link, or no problem", f.File)
		}
	}

	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, got.Files[0].URL, nil)
	if err != nil {
		t.Fatal("the link isn't a link")
	}
	file, err := (&http.Client{Timeout: 30 * time.Second}).Do(request)
	if err != nil {
		t.Fatal("S3 didn't answer")
	}
	defer func() { _ = file.Body.Close() }()
	data, err := io.ReadAll(file.Body)
	if err != nil || file.StatusCode != http.StatusOK || string(data) != upload {
		t.Errorf("the status is %d, or it isn't the file", file.StatusCode)
	}
	for name, want := range map[string]string{
		"Content-Type": "application/octet-stream", "Content-Disposition": "attachment; filename=raw",
	} {
		if value := file.Header.Get(name); value != want {
			t.Errorf("%s is %q, not %q", name, value, want)
		}
	}
}

func TestCoreLinkFilesThatAreNotTheCallers(t *testing.T) {
	stored := storeMessage(t)
	isNotFound(t, "another account", linkFiles(t, madeup.OtherAccount, stored.MessageID, "raw"))

	reply := linkFiles(t, madeup.Account, noThread, "raw")
	var got fileLinks
	reply.JSON(&got)
	if reply.Status != http.StatusOK || len(got.Files) != 1 || got.Files[0].Problem != "notFound" || got.Files[0].URL != "" {
		t.Errorf("no such message: the status is %d, or there is a link", reply.Status)
	}
}

func TestCoreLinkFilesNeedsOurLogin(t *testing.T) {
	needsOurLogin(t, func(client smoke.CoreClient) *deploytest.Reply {
		return client.LinkFiles(smoke.CoreLinkFilesRequest{
			Acct: madeup.Account, Body: map[string]any{"files": []any{map[string]any{"message": noThread, "file": "raw"}}},
		})
	})
}
