package intake

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

const (
	hash     = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" // of abc
	checksum = "ungWv48Bz+pBQUDeXa4iI7ADYaOWF3qctBD/YfIAFa0="                     // the same, as S3 has it
	noHash   = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" // of nothing
	settings = `{"PK":{"S":"A#a1#STATE"},"SK":{"S":"META"}}`
)

var now = time.Date(2026, 12, 30, 0, 0, 0, 5000, time.UTC)

// answers has the account's settings and the message, if they are there.
func answers(found ...string) dynamotest.Answer {
	return func(r dynamotest.Request) (int, string) {
		if r.Operation == "BatchGetItem" {
			return http.StatusOK, `{"Responses":{"main":[` + strings.Join(found, ",") + `]}}`
		}
		return http.StatusOK, `{}`
	}
}

func intake(config aws.Config) *Intake {
	i := New(config, adding(config), "main", "files", "a1")
	i.now = func() time.Time { return now }
	return i
}

func file(id string) File {
	return File{ID: id, Role: "raw", Size: 3, SHA256: hash, MediaType: "message/rfc822"}
}

func TestMessageID(t *testing.T) {
	// A change to how it is made would store every message again, so this one is written out.
	id := MessageID("a1", "madeup", "key")
	if id != "up4r45ll3njsnr64yytok4fjuj" {
		t.Errorf("the ID is %s", id)
	}
	for _, other := range []string{
		MessageID("a2", "madeup", "key"), MessageID("a1", "madeupk", "ey"),
		MessageID("a1m", "adeup", "key"), MessageID("a1", "madeup", "key2"),
	} {
		if other == id {
			t.Error("two messages have the same ID")
		}
	}
}

func TestPrepareGivesLinks(t *testing.T) {
	server := dynamotest.New(t, answers(settings))
	got, err := intake(server.Config()).Prepare(t.Context(), "madeup", "key", []File{file("raw"), {
		ID: "p-1", Role: "attachment", Size: 0, SHA256: noHash, MediaType: "text/plain",
	}, {
		ID: "p-2", Role: "attachment", Size: 3, SHA256: hash, MediaType: "text/plain", Charset: "windows-1252",
	}})
	if err != nil {
		t.Fatal(err)
	}
	id := MessageID("a1", "madeup", "key")
	if got.MessageID != id || got.Exists || len(got.Uploads) != 3 {
		t.Fatalf("the answer is %+v", got)
	}
	if want := time.Date(2026, 12, 30, 0, 15, 0, 0, time.UTC); !got.ExpiresAt.Equal(want) {
		t.Errorf("the links expire at %s", got.ExpiresAt)
	}
	for i, want := range []struct{ id, size, mediaType, hash, checksum string }{
		{"raw", "3", "message/rfc822", hash, checksum},
		{"p-1", "0", "text/plain", noHash, "47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU="},
		{"p-2", "3", "text/plain; charset=windows-1252", hash, checksum},
	} {
		upload := got.Uploads[i]
		link, err := url.Parse(upload.URL)
		if err != nil {
			t.Fatal(err)
		}
		if upload.ID != want.id || !strings.HasSuffix(link.Path, "/files/mail/a1/"+id+"/"+want.id+"-"+want.hash) {
			t.Errorf("upload %d is %s to %s", i, upload.ID, link.Path)
		}
		headers := map[string]string{
			"Content-Length": want.size, "Content-Type": want.mediaType, "If-None-Match": "*", "X-Amz-Checksum-Sha256": want.checksum,
		}
		if fmt.Sprint(upload.Headers) != fmt.Sprint(headers) {
			t.Errorf("the headers are %v", upload.Headers)
		}
		if want.size == "0" {
			continue // the SDK signs no size or type for an empty file. The hash is enough to hold it to that
		}
		signed := ";" + link.Query().Get("X-Amz-SignedHeaders") + ";"
		for name := range headers {
			if !strings.Contains(signed, ";"+strings.ToLower(name)+";") {
				t.Errorf("%s isn't signed, so S3 wouldn't hold the upload to it", name)
			}
		}
		if link.Query().Get("X-Amz-Expires") != "900" {
			t.Error("the link doesn't last 15 minutes")
		}
	}
}

func TestPrepareReadsAndWritesRows(t *testing.T) {
	server := dynamotest.New(t, answers(settings))
	if _, err := intake(server.Config()).Prepare(t.Context(), "madeup", "key", []File{file("raw")}); err != nil {
		t.Fatal(err)
	}
	requests := server.Requests()
	if len(requests) != 2 || requests[0].Operation != "BatchGetItem" || requests[1].Operation != "PutItem" {
		t.Fatalf("the requests are %v", requests)
	}
	read, _ := json.Marshal(requests[0].Body["RequestItems"])
	id := MessageID("a1", "madeup", "key")
	for _, want := range []string{
		`"ConsistentRead":true`, `{"PK":{"S":"A#a1#STATE"},"SK":{"S":"META"}}`, `{"PK":{"S":"A#a1#M#` + id + `"},"SK":{"S":"META"}}`,
	} {
		if !strings.Contains(string(read), want) {
			t.Errorf("the read has no %s: %s", want, read)
		}
	}
	item := requests[1].Body["Item"].(map[string]any)
	if rev, _ := json.Marshal(item[rows.Rev]); len(rev) < 26 {
		t.Errorf("the row's rev is %s", rev)
	}
	delete(item, rows.Rev)
	written, _ := json.Marshal(item)
	want := `{"PK":{"S":"A#a1#PREP"},"SK":{"S":"` + id + `"},"at":{"N":"1798588800"},` +
		`"files":{"L":[{"M":{"hash":{"B":"` + checksum + `"},"id":{"S":"raw"},"mediaType":{"S":"message/rfc822"},"role":{"S":"raw"},"size":{"N":"3"}}}]}}`
	if string(written) != want {
		t.Errorf("the row is %s", written)
	}
}

func TestTheRowHasTheCharset(t *testing.T) {
	f := file("raw")
	f.Charset = "windows-1252"
	item, err := prepRow("a1", "m1", now, []File{f})
	if err != nil {
		t.Fatal(err)
	}
	row, _ := json.Marshal(item)
	if !strings.Contains(string(row), `"charset":{"Value":"windows-1252"}`) {
		t.Errorf("the row is %s", row)
	}
}

func TestPrepareAMessageThatIsStored(t *testing.T) {
	id := MessageID("a1", "madeup", "key")
	server := dynamotest.New(t, answers(settings, `{"PK":{"S":"A#a1#M#`+id+`"},"SK":{"S":"META"}}`))
	got, err := intake(server.Config()).Prepare(t.Context(), "madeup", "key", []File{file("raw")})
	if err != nil {
		t.Fatal(err)
	}
	if got.MessageID != id || !got.Exists || got.Uploads != nil || !got.ExpiresAt.IsZero() {
		t.Errorf("the answer is %+v", got)
	}
	if len(server.Requests()) != 1 {
		t.Error("something was written")
	}
}

func TestPrepareFails(t *testing.T) {
	for name, tc := range map[string]struct {
		answer dynamotest.Answer
		want   error
	}{
		"no such account": {answers(), ErrNoAccount},
		"the read":        {func(dynamotest.Request) (int, string) { return dynamotest.Denied() }, nil},
		"not all was read": {func(dynamotest.Request) (int, string) {
			return http.StatusOK, `{"Responses":{"main":[]},"UnprocessedKeys":{"main":{"Keys":[` + settings + `]}}}`
		}, nil},
		"the write": {func(r dynamotest.Request) (int, string) {
			if r.Operation == "PutItem" {
				return dynamotest.Denied()
			}
			return answers(settings)(r)
		}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := intake(dynamotest.New(t, tc.answer).Config()).Prepare(t.Context(), "madeup", "key", []File{file("raw")})
			if err == nil || errors.Is(err, ErrNoAccount) != (tc.want != nil) {
				t.Errorf("the error is %v", err)
			}
		})
	}
}

// A link dies with the credentials that signed it.
func TestLinksEndWithTheCredentials(t *testing.T) {
	config := dynamotest.New(t, answers(settings)).Config()
	expires := now.Add(5 * time.Minute)
	adder := config
	adder.Credentials = aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
		return aws.Credentials{AccessKeyID: "adder", SecretAccessKey: "made-up", CanExpire: true, Expires: expires}, nil
	})
	i := New(config, adder, "main", "files", "a1")
	i.now = func() time.Time { return now }
	got, err := i.Prepare(t.Context(), "madeup", "key", []File{file("raw")})
	if err != nil {
		t.Fatal(err)
	}
	if !got.ExpiresAt.Equal(expires.Truncate(time.Second)) {
		t.Errorf("the links expire at %s", got.ExpiresAt)
	}
}

// biggest is as many files as a message can have, each with the longest of everything.
func biggest() []File {
	files := make([]File, 1001)
	for i := range files {
		files[i] = File{
			ID: strings.Repeat("x", 60) + strconv.Itoa(1000+i), Role: "attachment", Size: 5 << 30, SHA256: hash,
			MediaType: "application/" + strings.Repeat("x", 115), Charset: strings.Repeat("x", 40),
		}
	}
	return files
}

func TestTheBiggestRowFits(t *testing.T) {
	item, err := prepRow("a1", MessageID("a1", "madeup", "key"), now, biggest())
	if err != nil {
		t.Fatal(err)
	}
	if size := rows.Size(item); size > rows.MaxSize {
		t.Errorf("the row has %d bytes", size)
	}
}

func TestHashMustBeHex(t *testing.T) {
	bad := file("raw")
	bad.SHA256 = "not hex"
	if _, err := intake(dynamotest.New(t, answers(settings)).Config()).Prepare(t.Context(), "madeup", "key", []File{bad}); err == nil {
		t.Error("a hash that isn't hex was taken")
	}
}
