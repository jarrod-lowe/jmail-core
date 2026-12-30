package ingest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit/committest"
)

// limited is a caller whose credentials reach only what the limits in rdk/ingest.yaml say, as AWS would have it. So a
// call that uses the wrong ones fails its test.
type limited struct {
	t       *testing.T
	aws     aws.Config        // the stand-in for AWS
	account string            // in the call's path
	broken  string            // the limit that lets everything through, or none
	missing string            // the limit that gives no credentials, or none
	heard   *committest.Heard // what the listeners hear, if a test wants to know
}

func (l *limited) Directory(context.Context) (aws.Config, error) {
	return l.only("directory", func(r *http.Request, body []byte) bool {
		return operation(r) == "GetItem" && (partitionsStart(body, "ADDR#") || partitionsStart(body, "MODULES"))
	})
}

func (l *limited) Manifests(context.Context) (aws.Config, error) {
	return l.only("manifests", func(r *http.Request, body []byte) bool {
		return operation(r) != "" && partitionsStart(body, "MODULES")
	})
}

func (l *limited) OneAccount(context.Context) (aws.Config, error) {
	return l.only("one-account", func(r *http.Request, body []byte) bool {
		if operation(r) != "" {
			return partitionsStart(body, "A#"+l.account+"#")
		}
		if r.Method != http.MethodGet {
			return false
		}
		folder := "mail/" + l.account + "/"
		if r.URL.Query().Get("list-type") == "2" {
			return strings.HasPrefix(r.URL.Query().Get("prefix"), folder)
		}
		return strings.HasPrefix(r.URL.Path, "/files/"+folder)
	})
}

func (l *limited) NewFiles(context.Context) (aws.Config, error) {
	return l.only("new-files", func(r *http.Request, _ []byte) bool {
		return operation(r) == "" && r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/files/mail/"+l.account+"/")
	})
}

// only is a config that AWS lets do no more than what allows says.
func (l *limited) only(limit string, allows func(r *http.Request, body []byte) bool) (aws.Config, error) {
	if l.missing == limit {
		return aws.Config{}, errors.New("made up: there are no credentials")
	}
	to, err := url.Parse(*l.aws.BaseEndpoint)
	if err != nil {
		return aws.Config{}, err
	}
	proxy := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(to) }}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "", http.StatusInternalServerError)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		switch {
		case l.broken == limit || allows(r, body):
			proxy.ServeHTTP(w, r)
		case operation(r) != "":
			status, denied := dynamotest.Denied()
			w.Header().Set("Content-Type", "application/x-amz-json-1.0")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, denied)
		default:
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, "<Error><Code>AccessDenied</Code></Error>")
		}
	}))
	l.t.Cleanup(server.Close)
	config := l.aws.Copy()
	config.BaseEndpoint = &server.URL
	return config, nil
}

// operation is DynamoDB's, or nothing for a request to S3.
func operation(r *http.Request) string {
	return strings.TrimPrefix(r.Header.Get("X-Amz-Target"), "DynamoDB_20120810.")
}

// partitionsStart says whether every row that a request to DynamoDB names has a partition key that starts like this. A
// request that names none, such as a scan, doesn't pass.
func partitionsStart(body []byte, start string) bool {
	var request any
	if json.Unmarshal(body, &request) != nil {
		return false
	}
	found, right := 0, true
	var look func(any)
	look = func(value any) {
		switch v := value.(type) {
		case []any:
			for _, of := range v {
				look(of)
			}
		case map[string]any:
			for name, of := range v {
				if text, ok := of.(map[string]any); ok && (name == "PK" || name == ":pk") {
					key, _ := text["S"].(string)
					found, right = found+1, right && strings.HasPrefix(key, start)
				}
				look(of)
			}
		}
	}
	look(request)
	return found > 0 && right
}
