// Package vectortest stands in for S3 Vectors in tests.
package vectortest

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jarrod-lowe/jmail-core/internal/awstest"
)

// Object is JSON, as the code sent it or as AWS gives it.
type Object = map[string]any

// Request is what the code sent: the name of the operation, such as GetIndex, and its input.
type Request struct {
	Operation string
	Body      Object
}

// Index is the name of the index that it is about, if it is about one.
func (r Request) Index() string {
	name, _ := r.Body["indexName"].(string)
	return name
}

const pageSize = 2 // so that whoever lists indexes has to ask for the next page

// Vectors stands in for the vector buckets of an AWS account, whose indexes hold no vectors. Set the fields before the
// first request.
type Vectors struct {
	// Mode is that of each index that is made. Empty is ENHANCED.
	Mode string
	// Before is called before each request, and may make or remove an index.
	Before func(Request)
	// Refuse gives the code of the error for a request, or nothing to let it through.
	Refuse func(Request) string

	t       testing.TB
	mu      sync.Mutex
	indexes map[string]Object
	got     []Request
}

// New is for a test. It has no indexes.
func New(t testing.TB) *Vectors { return &Vectors{t: t, indexes: map[string]Object{}} }

// Config is for a client of S3 Vectors alone.
func (v *Vectors) Config() aws.Config {
	none := http.NotFoundHandler()
	return awstest.New(v.t, none, none).WithVectors(v).Config()
}

// Make makes an index, or replaces one. The settings are as GetIndex gives them, and can be left out.
func (v *Vectors) Make(name string, settings Object) {
	v.mu.Lock()
	defer v.mu.Unlock()
	made := Object{
		"indexName": name, "vectorBucketName": "made-up", "indexArn": "made-up", "creationTime": 1, "dataType": "float32",
		"dimension": 1024, "distanceMetric": "cosine", "indexMode": "ENHANCED",
	}
	maps.Copy(made, settings)
	v.indexes[name] = made
}

// Names are those of the indexes that there are, sorted.
func (v *Vectors) Names() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return slices.Sorted(maps.Keys(v.indexes))
}

// Requests are those that arrived so far.
func (v *Vectors) Requests() []Request {
	v.mu.Lock()
	defer v.mu.Unlock()
	return slices.Clone(v.got)
}

// Asked is how many requests there were with this name.
func (v *Vectors) Asked(operation string) int {
	return len(slices.DeleteFunc(v.Requests(), func(r Request) bool { return r.Operation != operation }))
}

func (v *Vectors) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	request := Request{Operation: strings.TrimPrefix(r.URL.Path, "/")}
	if err := json.NewDecoder(r.Body).Decode(&request.Body); err != nil {
		http.Error(w, "", http.StatusInternalServerError)
		return
	}
	if v.Before != nil {
		v.Before(request)
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.got = append(v.got, request)
	if v.Refuse != nil {
		if code := v.Refuse(request); code != "" {
			refuse(w, code)
			return
		}
	}
	index := v.indexes[request.Index()]
	switch request.Operation {
	case "CreateIndex":
		if index != nil {
			refuse(w, "ConflictException")
			return
		}
		made := maps.Clone(request.Body)
		made["indexArn"], made["creationTime"], made["indexMode"] = "made-up", 1, "ENHANCED"
		if v.Mode != "" {
			made["indexMode"] = v.Mode
		}
		v.indexes[request.Index()] = made
		reply(w, Object{"indexArn": "made-up"})
	case "ListIndexes":
		v.list(w, request.Body)
	case "DeleteIndex": // AWS says nothing of one that isn't there
		delete(v.indexes, request.Index())
		reply(w, Object{})
	case "GetIndex", "QueryVectors":
		switch {
		case index == nil:
			refuse(w, "NotFoundException")
		case request.Operation == "GetIndex":
			reply(w, Object{"index": index})
		default:
			reply(w, Object{"vectors": []any{}, "distanceMetric": "cosine"})
		}
	default:
		v.t.Errorf("the stand-in for S3 Vectors doesn't know %s", request.Operation)
		refuse(w, "ValidationException")
	}
}

func (v *Vectors) list(w http.ResponseWriter, asked Object) {
	after, _ := asked["nextToken"].(string)
	names := slices.DeleteFunc(slices.Sorted(maps.Keys(v.indexes)), func(name string) bool { return name <= after })
	page := Object{}
	if len(names) > pageSize {
		names = names[:pageSize]
		page["nextToken"] = names[pageSize-1]
	}
	found := []any{}
	for _, name := range names {
		found = append(found, Object{"indexName": name, "indexArn": "made-up", "vectorBucketName": "made-up", "creationTime": 1})
	}
	page["indexes"] = found
	reply(w, page)
}

func reply(w http.ResponseWriter, body Object) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

// refuse answers with an error, whose text has what AWS's would have: names that are not for a log.
func refuse(w http.ResponseWriter, code string) {
	status := map[string]int{
		"AccessDeniedException": http.StatusForbidden, "NotFoundException": http.StatusNotFound,
		"ConflictException": http.StatusConflict, "ValidationException": http.StatusBadRequest,
	}[code]
	if status == 0 {
		status = http.StatusInternalServerError
	}
	w.Header().Set("X-Amzn-Errortype", code)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(Object{"message": "secret"})
}
