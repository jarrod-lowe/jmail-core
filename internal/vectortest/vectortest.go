// Package vectortest stands in for S3 Vectors in tests.
package vectortest

import (
	"bytes"
	"encoding/json"
	"io"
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

// What AWS takes, as "Limitations and restrictions" in its guide to S3 Vectors says.
const (
	maxAtOnce     = 500
	maxGet        = 100
	maxRequest    = 20 << 20
	maxMetadata   = 100 << 10
	maxFilterable = 40 << 10
	maxString     = 2 << 10 // for one that can be a filter
)

// Vector is one that is in an index.
type Vector struct {
	Data     []float32
	Metadata Object
}

// Vectors stands in for the vector buckets of an AWS account. It keeps vectors, and finds them, as query.go says. Set the
// fields before the first request.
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
	stored  map[string]map[string]Vector // by index and key
	made    int                          // how many indexes, as each has another time
	got     []Request
}

// New is for a test. It has no indexes.
func New(t testing.TB) *Vectors {
	return &Vectors{t: t, indexes: map[string]Object{}, stored: map[string]map[string]Vector{}}
}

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
		"indexName": name, "vectorBucketName": "made-up", "indexArn": "made-up", "creationTime": v.time(), "dataType": "float32",
		"dimension": 1024, "distanceMetric": "cosine", "indexMode": "ENHANCED",
	}
	maps.Copy(made, settings)
	v.indexes[name] = made
}

func (v *Vectors) time() int {
	v.made++
	return 1_800_000_000 + v.made
}

// Delete deletes an index with all that is in it.
func (v *Vectors) Delete(name string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.indexes, name)
	delete(v.stored, name)
}

// Stored gives the vectors in an index, by their key.
func (v *Vectors) Stored(name string) map[string]Vector {
	v.mu.Lock()
	defer v.mu.Unlock()
	return maps.Clone(v.stored[name])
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
	data, err := io.ReadAll(r.Body)
	if err == nil {
		err = json.Unmarshal(data, &request.Body)
	}
	if err != nil {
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
		made["indexArn"], made["creationTime"], made["indexMode"] = "made-up", v.time(), "ENHANCED"
		if v.Mode != "" {
			made["indexMode"] = v.Mode
		}
		v.indexes[request.Index()] = made
		reply(w, Object{"indexArn": "made-up"})
	case "ListIndexes":
		v.list(w, request.Body)
	case "DeleteIndex": // AWS says nothing of one that isn't there
		delete(v.indexes, request.Index())
		delete(v.stored, request.Index())
		reply(w, Object{})
	case "PutVectors":
		switch {
		case index == nil:
			refuse(w, "NotFoundException")
		case len(data) > maxRequest || !v.put(request, index):
			refuse(w, "ValidationException")
		default:
			reply(w, Object{})
		}
	case "DeleteVectors": // AWS says nothing of a key that isn't there
		var asked struct{ Keys []string }
		switch {
		case index == nil:
			refuse(w, "NotFoundException")
		case !again(request.Body, &asked) || len(asked.Keys) == 0 || len(asked.Keys) > maxAtOnce:
			refuse(w, "ValidationException")
		default:
			for _, key := range asked.Keys {
				delete(v.stored[request.Index()], key)
			}
			reply(w, Object{})
		}
	case "GetIndex", "QueryVectors", "GetVectors":
		switch {
		case index == nil:
			refuse(w, "NotFoundException")
		case request.Operation == "GetIndex":
			reply(w, Object{"index": index})
		case request.Operation == "GetVectors":
			v.get(w, request)
		default:
			v.query(w, request, index)
		}
	default:
		v.t.Errorf("the stand-in for S3 Vectors doesn't know %s", request.Operation)
		refuse(w, "ValidationException")
	}
}

// get gives vectors by their keys. It leaves out those that aren't there, as AWS does.
func (v *Vectors) get(w http.ResponseWriter, r Request) {
	var asked struct {
		Keys           []string
		ReturnMetadata bool
	}
	if !again(r.Body, &asked) || len(asked.Keys) == 0 || len(asked.Keys) > maxGet {
		refuse(w, "ValidationException")
		return
	}
	found := []any{}
	for _, key := range asked.Keys {
		if vector, ok := v.stored[r.Index()][key]; ok {
			one := Object{"key": key}
			if asked.ReturnMetadata {
				one["metadata"] = vector.Metadata
			}
			found = append(found, one)
		}
	}
	reply(w, Object{"vectors": found})
}

// put stores vectors, if AWS would take all of them.
func (v *Vectors) put(r Request, index Object) bool {
	var asked struct {
		Vectors []struct {
			Key  string
			Data struct {
				Float32 []float32 `json:"float32"`
			}
			Metadata map[string]json.RawMessage
		}
	}
	settings, _ := index["metadataConfiguration"].(Object)
	notFilters, _ := settings["nonFilterableMetadataKeys"].([]any)
	if !again(r.Body, &asked) || len(asked.Vectors) == 0 || len(asked.Vectors) > maxAtOnce {
		return false
	}
	stored := map[string]Vector{}
	for _, one := range asked.Vectors {
		_, twice := stored[one.Key]
		if one.Key == "" || twice || len(one.Data.Float32) != 1024 {
			return false
		}
		all, filterable := 2, 2
		for name, value := range one.Metadata {
			size := len(name) + len(value) + 4 // quotes, a colon and a comma
			all += size
			if slices.Contains(notFilters, any(name)) {
				continue
			}
			filterable += size
			var list []string
			if err := json.Unmarshal(value, &list); err != nil {
				var text string
				_ = json.Unmarshal(value, &text) // a number stays empty
				list = []string{text}
			}
			if slices.ContainsFunc(list, func(text string) bool { return len(text) > maxString }) {
				return false
			}
		}
		var metadata Object
		if all > maxMetadata || filterable > maxFilterable || !again(one.Metadata, &metadata) {
			return false
		}
		stored[one.Key] = Vector{Data: one.Data.Float32, Metadata: metadata}
	}
	if v.stored[r.Index()] == nil {
		v.stored[r.Index()] = map[string]Vector{}
	}
	maps.Copy(v.stored[r.Index()], stored)
	return true
}

// again reads JSON that was read before as something else.
func again(from, to any) bool {
	var data bytes.Buffer
	encoder := json.NewEncoder(&data)
	encoder.SetEscapeHTML(false)
	return encoder.Encode(from) == nil && json.Unmarshal(data.Bytes(), to) == nil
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
