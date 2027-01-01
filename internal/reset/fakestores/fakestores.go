// Package fakestores stands in for core's table, its bucket of files and its search indexes, for the tests of a reset. It holds only the
// keys of rows, and the names and versions of files, and gives two at a time.
package fakestores

import (
	"cmp"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jarrod-lowe/jmail-core/internal/awstest"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/vectortest"
)

const pageSize = 2

// Row is the key of a row.
type Row struct{ PK, SK string }

type version struct {
	name   string
	number int
	marker bool // a delete marker
}

// Stores are the three. Set the fields before the first request.
type Stores struct {
	// Before is called before each request, with its name, such as Scan. It may change what is stored.
	Before func(operation string)
	// Unprocessed is how many times DynamoDB leaves the last row of a deletion.
	Unprocessed int
	// Refusal is the code of the error in S3's reply to a deletion, whose status is still 200. Empty is no error.
	Refusal string

	// Vectors has the indexes.
	Vectors *vectortest.Vectors

	t        testing.TB
	config   aws.Config
	mu       sync.Mutex
	rows     []Row
	versions []version
	made     int
	buckets  map[string]bool
	asked    []string
}

// New starts them, with nothing in them.
func New(t testing.TB) *Stores {
	t.Helper()
	s := &Stores{t: t, buckets: map[string]bool{}, Vectors: vectortest.New(t)}
	table := dynamotest.New(t, s.table)
	s.config = awstest.New(t, table, http.HandlerFunc(s.bucket)).WithVectors(s.Vectors).Config()
	return s
}

// Config is for the clients of all of them.
func (s *Stores) Config() aws.Config { return s.config }

// AddRow stores a row.
func (s *Stores) AddRow(pk, sk string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if row := (Row{pk, sk}); !slices.Contains(s.rows, row) {
		s.rows = append(s.rows, row)
	}
}

// AddFile stores a new version of a file.
func (s *Stores) AddFile(name string) { s.add(name, false) }

// AddMarker deletes a file as S3 does without a version ID: it only adds a delete marker.
func (s *Stores) AddMarker(name string) { s.add(name, true) }

func (s *Stores) add(name string, marker bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.made++
	s.versions = append(s.versions, version{name, s.made, marker})
}

// Rows are those that are there, sorted.
func (s *Stores) Rows() []Row {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sorted()
}

func (s *Stores) sorted() []Row {
	return slices.SortedFunc(slices.Values(s.rows), func(a, b Row) int {
		return cmp.Or(strings.Compare(a.PK, b.PK), strings.Compare(a.SK, b.SK))
	})
}

// Versions is how many versions and delete markers there are.
func (s *Stores) Versions() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.versions)
}

// Asked is how many requests there were with this name.
func (s *Stores) Asked(operation string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(slices.DeleteFunc(slices.Clone(s.asked), func(a string) bool { return a != operation }))
}

// Buckets are the names that the bucket was asked for by.
func (s *Stores) Buckets() map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buckets
}

func (s *Stores) start(operation string) {
	if s.Before != nil {
		s.Before(operation)
	}
	s.mu.Lock()
	s.asked = append(s.asked, operation)
}

type object = map[string]any

func text(key any, name string) string {
	return key.(object)[name].(object)["S"].(string)
}

func (s *Stores) table(r dynamotest.Request) (int, string) {
	s.start(r.Operation)
	defer s.mu.Unlock()
	switch {
	case r.Operation == "Scan" && r.Body["ConsistentRead"] == true && r.Body["ProjectionExpression"] == "PK, SK" &&
		r.Body["TableName"] == "jmail-core-test-main":
		return s.scan(r.Body["ExclusiveStartKey"])
	case r.Operation == "BatchWriteItem":
		return s.batch(r.Body["RequestItems"].(object))
	}
	s.t.Errorf("the stand-in doesn't know this %s: %v", r.Operation, r.Body)
	return dynamotest.Denied()
}

func (s *Stores) scan(after any) (int, string) {
	found := s.sorted()
	if after != nil {
		last := Row{text(after, "PK"), text(after, "SK")}
		found = slices.DeleteFunc(found, func(r Row) bool {
			return cmp.Or(strings.Compare(r.PK, last.PK), strings.Compare(r.SK, last.SK)) <= 0
		})
	}
	reply := object{}
	items := []object{}
	for _, r := range found[:min(pageSize, len(found))] {
		items = append(items, object{"PK": object{"S": r.PK}, "SK": object{"S": r.SK}})
	}
	if len(found) > pageSize {
		reply["LastEvaluatedKey"] = items[pageSize-1]
	}
	reply["Items"] = items
	return answer(reply)
}

func (s *Stores) batch(tables object) (int, string) {
	left := object{}
	for table, v := range tables {
		requests := v.([]any)
		if len(requests) == 0 || len(requests) > 25 {
			s.t.Errorf("a request deletes %d rows", len(requests))
		}
		if s.Unprocessed > 0 {
			s.Unprocessed--
			left[table] = requests[len(requests)-1:]
			requests = requests[:len(requests)-1]
		}
		for _, request := range requests {
			key := request.(object)["DeleteRequest"].(object)["Key"]
			gone := Row{text(key, "PK"), text(key, "SK")}
			s.rows = slices.DeleteFunc(s.rows, func(r Row) bool { return r == gone })
		}
	}
	return answer(object{"UnprocessedItems": left})
}

func answer(body object) (int, string) {
	data, err := json.Marshal(body)
	if err != nil {
		panic(err)
	}
	return http.StatusOK, string(data)
}

type entry struct {
	Key       string
	VersionID string `xml:"VersionId"`
	IsLatest  bool
}

type page struct {
	XMLName     xml.Name `xml:"ListVersionsResult"`
	Versions    []entry  `xml:"Version"`
	Markers     []entry  `xml:"DeleteMarker"`
	More        bool     `xml:"IsTruncated"`
	NextKey     string   `xml:"NextKeyMarker,omitempty"`
	NextVersion string   `xml:"NextVersionIdMarker,omitempty"`
}

func (s *Stores) bucket(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	w.Header().Set("Content-Type", "application/xml")
	name, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	switch {
	case r.Method == http.MethodGet && query.Has("versions"):
		s.start("ListObjectVersions")
		defer s.mu.Unlock()
		s.buckets[name] = true
		_ = xml.NewEncoder(w).Encode(s.list(query.Get("key-marker"), query.Get("version-id-marker")))
	case r.Method == http.MethodPost && query.Has("delete"):
		s.start("DeleteObjects")
		defer s.mu.Unlock()
		s.buckets[name] = true
		s.remove(w, r)
	default:
		s.t.Errorf("the stand-in for S3 doesn't know a %s of this kind", r.Method)
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// list gives a page in S3's order: by name, and the newest version first.
func (s *Stores) list(key, versionID string) page {
	order := func(a, b version) int {
		return cmp.Or(strings.Compare(a.name, b.name), cmp.Compare(b.number, a.number))
	}
	all := slices.SortedFunc(slices.Values(s.versions), order)
	p, given := page{}, 0
	number, _ := strconv.Atoi(versionID)
	for i, v := range all {
		if key != "" && order(v, version{name: key, number: number}) <= 0 {
			continue
		}
		if given == pageSize {
			p.More, p.NextKey, p.NextVersion = true, all[i-1].name, strconv.Itoa(all[i-1].number)
			break
		}
		given++
		e := entry{v.name, strconv.Itoa(v.number), i == 0 || all[i-1].name != v.name}
		if v.marker {
			p.Markers = append(p.Markers, e)
		} else {
			p.Versions = append(p.Versions, e)
		}
	}
	return p
}

func (s *Stores) remove(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return // the command was stopped
	}
	var ask struct {
		Objects []entry `xml:"Object"`
	}
	if xml.Unmarshal(body, &ask) != nil || len(ask.Objects) == 0 {
		s.t.Error("a deletion can't be read")
	}
	// S3 refuses a deletion with neither.
	if r.Header.Get("Content-Md5") == "" && r.Header.Get("X-Amz-Checksum-Crc32") == "" {
		s.t.Error("a deletion has no checksum")
	}
	failed := ""
	for i, o := range ask.Objects {
		if o.VersionID == "" {
			s.t.Error("a deletion has no version ID, so it would only add a delete marker")
		}
		at := slices.IndexFunc(s.versions, func(v version) bool {
			return v.name == o.Key && strconv.Itoa(v.number) == o.VersionID
		})
		switch {
		case at < 0: // S3 says that it is gone, and so it is
		case i == 0 && s.Refusal != "":
			v := s.versions[at]
			failed = fmt.Sprintf("<Error><Key>%s</Key><VersionId>%d</VersionId><Code>%s</Code><Message>No, %s</Message></Error>",
				v.name, v.number, s.Refusal, v.name)
		default:
			s.versions = slices.Delete(s.versions, at, at+1)
		}
	}
	_, _ = fmt.Fprintf(w, "<DeleteResult>%s</DeleteResult>", failed)
}
