package links_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/intake"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/links"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

func sign(t *testing.T, w *threadstest.World, wanted ...links.Wanted) (links.Signed, error) {
	t.Helper()
	return links.New(w.Config, w.Config, threadstest.Table, threadstest.Bucket, "a1").Sign(t.Context(), wanted)
}

func mustSign(t *testing.T, w *threadstest.World, wanted ...links.Wanted) links.Signed {
	t.Helper()
	signed, err := sign(t, w, wanted...)
	if err != nil {
		t.Fatal(err)
	}
	if len(signed.URLs) != len(wanted) {
		t.Fatalf("there are %d results, not %d", len(signed.URLs), len(wanted))
	}
	return signed
}

func download(t *testing.T, link string) string {
	t.Helper()
	reply, err := http.Get(link) //nolint:noctx // it is the stand-in's
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reply.Body.Close() }()
	data, err := io.ReadAll(reply.Body)
	if err != nil || reply.StatusCode != http.StatusOK {
		t.Fatalf("the status is %d: %v", reply.StatusCode, err)
	}
	return string(data)
}

var hello = contract.Content{Display: contract.Display{Text: "Hello"}, Text: contract.Text{Body: "Hello", Full: "Hello"}}

// many is for a message with so many files that its row can't list them.
func many(_ *contract.Envelope, files *[]intake.File) {
	for n := range 120 {
		*files = append(*files, threadstest.File(fmt.Sprint("p", n), "attachment"))
	}
}

func TestSign(t *testing.T) {
	w := threadstest.New(t, "a1")
	a, b := w.Store(hello, nil).MessageID, w.Store(hello, func(_ *contract.Envelope, files *[]intake.File) {
		*files = append(*files, threadstest.File("p1", "attachment"))
	}).MessageID
	before := time.Now()
	got := mustSign(t, w,
		links.Wanted{Message: b, File: "p1"}, links.Wanted{Message: a, File: "raw"}, links.Wanted{Message: a, File: "raw"},
		links.Wanted{Message: a, File: "p1"},      // which is only in the other
		links.Wanted{Message: a, File: "content"}, // which has the text for core in it
		links.Wanted{Message: a, File: "../" + b + "/p1"},
		links.Wanted{Message: "nosuchmessage", File: "raw"},
	)
	for i, there := range []bool{true, true, true, false, false, false, false} {
		if (got.URLs[i] != "") != there {
			t.Errorf("%d: there is a link: %v", i, !there)
		}
	}
	if download(t, got.URLs[1]) != "made up" || download(t, got.URLs[0]) != "" {
		t.Error("a link gives another file")
	}
	if left := got.ExpiresAt.Sub(before); left > 10*time.Minute+time.Second || left < 10*time.Minute-time.Second {
		t.Errorf("the links last %s", left)
	}
	link, err := url.Parse(got.URLs[0])
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"X-Amz-Expires": "600", "X-Amz-SignedHeaders": "host", // so that a browser can use it as it is
		"response-content-disposition": "attachment; filename=p1.txt",
	} {
		if value := link.Query().Get(name); value != want {
			t.Errorf("%s is %q", name, value)
		}
	}
}

func TestSignFindsFilesThatTheRowDoesNotList(t *testing.T) {
	w := threadstest.New(t, "a1")
	few, lots := w.Store(hello, nil).MessageID, w.Store(hello, many).MessageID
	got := mustSign(t, w,
		links.Wanted{Message: lots, File: "p119"}, links.Wanted{Message: lots, File: "p1"}, links.Wanted{Message: few, File: "raw"},
		links.Wanted{Message: lots, File: "p120"}, links.Wanted{Message: lots, File: "content"},
	)
	for i, there := range []bool{true, true, true, false, false} {
		if (got.URLs[i] != "") != there {
			t.Errorf("%d: there is a link: %v", i, !there)
		}
	}
	if !strings.Contains(got.URLs[0], "filename%3Dp119.txt") {
		t.Error("the file has lost its name")
	}
	download(t, got.URLs[0])

	// Nothing but the rows is read when they have it all, so this can't fail without the files.
	for name := range w.Files.Files() {
		w.Files.Remove(name)
	}
	mustSign(t, w, links.Wanted{Message: lots, File: "p1"}, links.Wanted{Message: few, File: "p1"})
	_, err := sign(t, w, links.Wanted{Message: lots, File: "p119"})
	if err == nil || strings.Contains(err.Error(), lots) {
		t.Errorf("without the envelope, the error is %v", err)
	}
}

// Each delivery stores an envelope, and only the first, which the row names, says what the files are.
func TestSignReadsTheEnvelopeThatTheRowNames(t *testing.T) {
	w := threadstest.New(t, "a1")
	lots := w.Store(hello, many).MessageID
	w.Change(lots, func(row rows.Item) { row["envelope"] = rows.Text(".envelope-none") })
	if _, err := sign(t, w, links.Wanted{Message: lots, File: "p119"}); err == nil {
		t.Error("it doesn't read the envelope that the row names")
	}
}

func TestLinksEndWithTheirCredentials(t *testing.T) {
	w := threadstest.New(t, "a1")
	message := w.Store(hello, nil).MessageID
	end := time.Now().Add(3 * time.Minute)
	w.Config.Credentials = aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
		return aws.Credentials{AccessKeyID: "made-up", SecretAccessKey: "made-up", CanExpire: true, Expires: end}, nil
	})
	if got := mustSign(t, w, links.Wanted{Message: message, File: "raw"}).ExpiresAt; !got.Equal(end.Truncate(time.Second)) {
		t.Errorf("they end at %s, not %s", got, end)
	}
}
