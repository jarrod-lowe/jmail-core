package ingest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/intake"
)

const (
	prepare = "POST /sys/v1/types/{type}/accounts/{acct}/messages:prepare"
	hash    = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
)

// found answers that these partitions have the rows that were asked for, and that the type is registered.
func found(partitions ...string) dynamotest.Answer {
	return func(r dynamotest.Request) (int, string) {
		switch r.Operation {
		case "GetItem":
			return http.StatusOK, `{"Item":{"manifest":{"S":"{\"type\":\"madeup\"}"}}}`
		case "PutItem":
			return http.StatusOK, `{}`
		}
		items := make([]string, 0, len(partitions))
		for _, p := range partitions {
			items = append(items, `{"PK":{"S":"`+p+`"}}`)
		}
		return http.StatusOK, `{"Responses":{"main":[` + strings.Join(items, ",") + `]}}`
	}
}

func fileJSON(id, mediaType string) string {
	return fmt.Sprintf(`{"id":%q,"role":"raw","size":3,"sha256":%q,"mediaType":%q}`, id, hash, mediaType)
}

func preparation(files ...string) string {
	return `{"dedupeKey":"k","files":[` + strings.Join(files, ",") + `]}`
}

func TestPrepareMessage(t *testing.T) {
	const settings = "A#a1#STATE"
	id := intake.MessageID("a1", "madeup", "k")
	good := preparation(fileJSON("raw", "text/plain"))
	for name, tc := range map[string]struct {
		answer        dynamotest.Answer
		account, body string
		status        int
		want          string // how the reply starts
	}{
		"new":             {found(settings), "a1", good, http.StatusOK, `{"exists":false,"expiresAt":"20`},
		"stored":          {found(settings, "A#a1#M#"+id), "a1", good, http.StatusOK, `{"exists":true,"messageId":"` + id + `"}`},
		"no such account": {found(), "a1", good, http.StatusNotFound, `{"error":{"kind":"notFound"}}`},
		"not an account's ID": {
			found(), "a#1", good, http.StatusBadRequest, `{"error":{"kind":"invalidRequest","fields":[{"in":"path","name":"acct"}]}}`,
		},
		"not registered": {
			func(dynamotest.Request) (int, string) { return http.StatusOK, `{}` }, "a1", good,
			http.StatusConflict, `{"error":{"fields":[{"in":"path","name":"type"}],"kind":"conflict"}}`,
		},
		"no files": {
			found(settings), "a1", preparation(),
			http.StatusBadRequest, `{"error":{"kind":"invalidRequest","fields":[{"in":"body","name":"/files"}]}}`,
		},
		"two files with one ID": {
			found(settings), "a1", preparation(fileJSON("a", "a/b"), fileJSON("b", "a/b"), fileJSON("a", "a/b")),
			http.StatusBadRequest, `{"error":{"fields":[{"in":"body","name":"/files/2/id"}],"kind":"invalidRequest"}}`,
		},
		"a field that there isn't": {
			found(settings), "a1", strings.Replace(good, "{", `{"extra":1,`, 1),
			http.StatusBadRequest, `{"error":{"kind":"invalidRequest","fields":[{"in":"body","name":""}]}}`,
		},
		"a field that a file hasn't": {
			found(settings), "a1", preparation(strings.Replace(fileJSON("a", "a/b"), "{", `{"name":"a",`, 1)),
			http.StatusBadRequest, `{"error":{"kind":"invalidRequest","fields":[{"in":"body","name":"/files/0"}]}}`,
		},
		"a media type that could end its header": {
			found(settings), "a1", preparation(fileJSON("a", "a/b\r\nx: y")),
			http.StatusBadRequest, `{"error":{"kind":"invalidRequest","fields":[{"in":"body","name":"/files/0/mediaType"}]}}`,
		},
		"a media type that only starts well": {
			found(settings), "a1", preparation(fileJSON("a", "a/b\n")),
			http.StatusBadRequest, `{"error":{"kind":"invalidRequest","fields":[{"in":"body","name":"/files/0/mediaType"}]}}`,
		},
		"a charset that could end its header": {
			found(settings), "a1", preparation(strings.Replace(fileJSON("a", "a/b"), "{", `{"charset":"utf-8; x=y",`, 1)),
			http.StatusBadRequest, `{"error":{"kind":"invalidRequest","fields":[{"in":"body","name":"/files/0/charset"}]}}`,
		},
		"the table can't be read": {
			func(dynamotest.Request) (int, string) { return dynamotest.Denied() }, "a1", good,
			http.StatusInternalServerError, `{"error":{"kind":"serverFail"}}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			reply := sendWith(t, prepare, dynamotest.New(t, tc.answer).Config(), tc.account, tc.body)
			if reply.Status != tc.status || !strings.HasPrefix(reply.Body, tc.want) {
				t.Errorf("the reply is %d %s", reply.Status, reply.Body)
			}
			if reply.Status == http.StatusOK && !strings.Contains(reply.Body, `"messageId":"`+id+`"`) {
				t.Error("the reply has another message's ID")
			}
			apitest.Check(t, "prepareMessage", reply)
		})
	}
}

// Lambda sends no more than 6 MB, and each link has the token of the credentials in it.
func TestTheBiggestReplyFits(t *testing.T) {
	config := dynamotest.New(t, found("A#a1#STATE")).Config()
	config.Credentials = aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
		// As long as AWS's own, with one in 32 of the characters that take three bytes in a link.
		token := strings.Repeat("abcdefghijklmnopqrstuvwxyz01234+", 48)
		return aws.Credentials{AccessKeyID: "ASIAMADEUPMADEUPMADE", SecretAccessKey: "made-up", SessionToken: token}, nil
	})
	files := make([]string, 1001)
	for i := range files {
		files[i] = strings.Replace(fileJSON(fmt.Sprintf("%060d%04d", 0, i), "application/"+strings.Repeat("x", 115)),
			"{", `{"charset":"`+strings.Repeat("x", 40)+`",`, 1)
	}
	reply := sendWith(t, prepare, config, "a1", preparation(files...))
	if reply.Status != http.StatusOK {
		t.Fatalf("the status is %d", reply.Status)
	}
	escaped, err := json.Marshal(reply.Body) // as it leaves the function, in the JSON that API Gateway gets
	if err != nil {
		t.Fatal(err)
	}
	const most = 6 << 20
	t.Logf("the reply has %d bytes", len(escaped))
	if len(escaped) > most-(1<<20) {
		t.Errorf("the reply has %d bytes, which is too near Lambda's %d", len(escaped), most)
	}
}
