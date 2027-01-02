// Package awstest stands in for S3, and for S3, DynamoDB and other services together, in tests.
package awstest

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
)

// Bucket is a stand-in for S3 with one bucket, whatever name it is asked for. It takes only uploads that core's role may
// make, which are those that say that the file is new, and that give its checksum. It reads files, and lists them two at
// a time, so that whoever lists them has to ask for the next page.
type Bucket struct {
	mu    sync.Mutex
	files map[string][]byte
}

// NewBucket makes one that is empty.
func NewBucket() *Bucket { return &Bucket{files: map[string][]byte{}} }

// Files gives the content of each file, by name.
func (b *Bucket) Files() map[string][]byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	files := make(map[string][]byte, len(b.files))
	for name, data := range b.files {
		files[name] = slices.Clone(data)
	}
	return files
}

// Remove takes a file away.
func (b *Bucket) Remove(name string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.files, name)
}

const pageSize = 2

type page struct {
	XMLName  xml.Name `xml:"ListBucketResult"`
	Contents []object
	More     bool   `xml:"IsTruncated"`
	Next     string `xml:"NextContinuationToken,omitempty"`
}

type object struct {
	Key  string
	Size int
}

func (b *Bucket) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "", http.StatusInternalServerError)
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	_, name, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/") // after the bucket's
	switch {
	case r.Method == http.MethodPut:
		hash := sha256.Sum256(body)
		sent := r.Header.Get("X-Amz-Checksum-Sha256")
		switch {
		case r.Header.Get("If-None-Match") != "*" || sent == "":
			refuse(w, http.StatusForbidden, "AccessDenied")
		case sent != base64.StdEncoding.EncodeToString(hash[:]):
			refuse(w, http.StatusBadRequest, "BadDigest")
		case b.files[name] != nil:
			refuse(w, http.StatusPreconditionFailed, "PreconditionFailed")
		default:
			b.files[name] = append([]byte{}, body...)
		}
	case r.Method == http.MethodGet && r.URL.Query().Get("list-type") == "2":
		var names []string
		for name := range b.files {
			if strings.HasPrefix(name, r.URL.Query().Get("prefix")) && name > r.URL.Query().Get("continuation-token") {
				names = append(names, name)
			}
		}
		slices.Sort(names)
		p := page{More: len(names) > pageSize}
		if p.More {
			names = names[:pageSize]
			p.Next = names[pageSize-1]
		}
		for _, name := range names {
			p.Contents = append(p.Contents, object{name, len(b.files[name])})
		}
		w.Header().Set("Content-Type", "application/xml")
		_ = xml.NewEncoder(w).Encode(p)
	case r.Method == http.MethodGet && b.files[name] != nil:
		_, _ = w.Write(b.files[name])
	case r.Method == http.MethodGet:
		refuse(w, http.StatusNotFound, "NoSuchKey")
	default:
		refuse(w, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

func refuse(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, "<Error><Code>%s</Code></Error>", code)
}

// Fault is what goes wrong with a request.
type Fault int

// The faults. In both, the connection breaks before the reply.
const (
	None   Fault = iota
	Before       // nothing was done
	After        // it was done
)

// AWS stands in for DynamoDB and S3 at one address, and for S3 Vectors and Bedrock if it is given those. Bedrock in Oregon is
// apart, as it has another model.
type AWS struct {
	config  aws.Config
	mu      sync.Mutex
	count   int
	fault   func(request int) Fault
	vectors http.Handler
	models  http.Handler
	oregon  http.Handler
}

// New starts it.
func New(t testing.TB, dynamo, s3 http.Handler) *AWS {
	t.Helper()
	a := &AWS{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.count++
		fault := None
		if a.fault != nil {
			fault = a.fault(a.count)
		}
		vectors, models, oregon := a.vectors, a.models, a.oregon
		a.mu.Unlock()
		if fault == Before {
			panic(http.ErrAbortHandler)
		}
		to := s3
		if r.Header.Get("X-Amz-Target") != "" {
			to = dynamo
		}
		if vectors != nil && strings.Contains(r.Header.Get("Authorization"), "/s3vectors/") {
			to = vectors
		}
		if models != nil && strings.Contains(r.Header.Get("Authorization"), "/bedrock/") {
			to = models
		}
		if oregon != nil && strings.Contains(r.Header.Get("Authorization"), "/us-west-2/bedrock/") {
			to = oregon
		}
		if fault == After {
			to.ServeHTTP(httptest.NewRecorder(), r)
			panic(http.ErrAbortHandler)
		}
		to.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	a.config = aws.Config{
		Region:       "ap-southeast-2",
		BaseEndpoint: &server.URL,
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: "made-up", SecretAccessKey: "made-up"}, nil
		}),
		RetryMaxAttempts: 1,
	}
	return a
}

// Config is for the clients of all of them.
func (a *AWS) Config() aws.Config { return a.config }

// WithVectors adds a stand-in for S3 Vectors.
func (a *AWS) WithVectors(vectors http.Handler) *AWS {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.vectors = vectors
	return a
}

// WithModels adds a stand-in for Bedrock.
func (a *AWS) WithModels(models http.Handler) *AWS {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.models = models
	return a
}

// WithOregon adds a stand-in for Bedrock in Oregon.
func (a *AWS) WithOregon(models http.Handler) *AWS {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.oregon = models
	return a
}

// Fail makes requests go wrong from now on, and counts them from 1 again. With nil, none does.
func (a *AWS) Fail(fault func(request int) Fault) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.count, a.fault = 0, fault
}

// Count is how many requests there were since the last Fail.
func (a *AWS) Count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.count
}
