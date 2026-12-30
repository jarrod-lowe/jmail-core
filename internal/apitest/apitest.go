// Package apitest checks replies, and requests, against api/openapi.yaml, the API's document. It is only for tests.
//
// While core runs, rdk compares a reply with the document too, but it only logs a difference and sends the reply all
// the same. It doesn't compare the errors that core makes itself.
package apitest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/pb33f/libopenapi"
	validator "github.com/pb33f/libopenapi-validator"
	"github.com/pb33f/libopenapi-validator/config"
	"github.com/pb33f/libopenapi-validator/errors"
	v3 "github.com/pb33f/libopenapi/datamodel/high/v3"
)

// Reply is what a caller gets.
type Reply struct {
	Status      int
	ContentType string
	Body        string
}

// call is a call of the document, by its operationId.
type call struct {
	method   string
	path     string // with a made-up value for each variable
	function string // of core, that answers it
	catchAll bool   // it takes whatever has no call of its own, and answers 501
	replies  *v3.Responses
}

type document struct {
	calls     map[string]call
	validator validator.Validator
}

var load = sync.OnceValues(func() (*document, error) {
	_, here, _, _ := runtime.Caller(0)
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(here), "../../api/openapi.yaml"))
	if err != nil {
		return nil, err
	}
	return read(raw)
})

// anyMethod is how AWS writes a call that takes every method, and restOfPath a variable that takes the rest of the
// path. Neither is in OpenAPI's own standard, so the library can't see them. For it, such a call is a GET with a
// variable of the usual kind. Its replies are the same whatever the method and the path.
const (
	anyMethod  = "x-amazon-apigateway-any-method"
	restOfPath = "{path+}"
	usualRest  = "{restOfPath}"
)

var variable = regexp.MustCompile(`\{\w+\}`)

func read(raw []byte) (*document, error) {
	text := strings.NewReplacer(anyMethod+":", "get:", restOfPath, usualRest).Replace(string(raw))
	parsed, err := libopenapi.NewDocument([]byte(text))
	if err != nil {
		return nil, fmt.Errorf("the API's document: %w", err)
	}
	model, err := parsed.BuildV3Model()
	if err != nil {
		return nil, fmt.Errorf("the API's document: %w", err)
	}
	usual := ""
	if node, ok := model.Model.Extensions.Get("x-rdk-function"); ok {
		usual = node.Value
	}
	d := &document{calls: map[string]call{}}
	for path, item := range model.Model.Paths.PathItems.FromOldest() {
		for method, operation := range item.GetOperations().FromOldest() {
			function := usual
			if node, ok := operation.Extensions.Get("x-rdk-function"); ok {
				function = node.Value
			}
			d.calls[operation.OperationId] = call{
				method: strings.ToUpper(method), path: variable.ReplaceAllString(path, "x"), function: function,
				catchAll: strings.HasSuffix(path, usualRest), replies: operation.Responses,
			}
		}
	}
	var errs []error
	if d.validator, errs = validator.NewValidator(parsed, config.WithStrictMode(),
		// A signature's, and an envelope's variables, whose names are the type's own.
		config.WithStrictIgnoredHeadersExtra("X-Amz-Date", "X-Amz-Security-Token"), config.WithStrictIgnorePaths("$.body.variables.*"),
	); len(errs) > 0 {
		return nil, fmt.Errorf("the API's document: %w", errs[0])
	}
	return d, nil
}

// Check fails the test unless the document allows this reply to the call with this operationId. A field that the
// document doesn't have is not allowed. What it prints has names and places and never a value, as anyone can read the
// pipeline's log.
func Check(t testing.TB, operation string, reply Reply) {
	t.Helper()
	d, err := load()
	if err != nil {
		t.Fatal(err)
	}
	for _, problem := range d.problems(operation, reply) {
		t.Errorf("%s: the reply with the status %d is not what api/openapi.yaml says: %s", operation, reply.Status, problem)
	}
}

// Request says what the document doesn't allow in a request, a field that it doesn't have among that. As with Check, it
// never holds a value.
func Request(t testing.TB, request *http.Request) []string {
	t.Helper()
	d, err := load()
	if err != nil {
		t.Fatal(err)
	}
	_, failures := d.validator.ValidateHttpRequest(request)
	var found []string
	for _, failure := range failures {
		found = append(found, explain(failure)...)
	}
	return found
}

func (d *document) problems(operation string, reply Reply) []string {
	c, ok := d.calls[operation]
	if !ok {
		return []string{"it has no such call"}
	}
	// The library lets these two through.
	response, listed := c.replies.Codes.Get(strconv.Itoa(reply.Status))
	if listed {
		documented := response.Content != nil && response.Content.Len() > 0
		if documented && reply.Body == "" {
			return []string{"the body is missing"}
		}
		if !documented && (reply.Body != "" || reply.ContentType != "") {
			return []string{"there should be no body, and no content type"}
		}
	}
	request, err := http.NewRequest(c.method, "https://api.example"+c.path, nil)
	if err != nil {
		return []string{"its path can't be asked for"}
	}
	header := http.Header{}
	if reply.ContentType != "" {
		header.Set("Content-Type", reply.ContentType)
	}
	_, failures := d.validator.ValidateHttpResponse(request, &http.Response{
		StatusCode: reply.Status, Header: header, Body: io.NopCloser(strings.NewReader(reply.Body)), Request: request,
	})
	var found []string
	for _, failure := range failures {
		found = append(found, explain(failure)...)
	}
	return found
}

// explain says what is wrong. The library's reasons can have a value of the reply in them, so it uses only those that
// can't.
func explain(failure *errors.ValidationError) []string {
	if len(failure.SchemaValidationErrors) == 0 {
		return []string{failure.Message}
	}
	var found []string
	for _, e := range failure.SchemaValidationErrors {
		place, rule := e.FieldPath, e.KeywordLocation[strings.LastIndex(e.KeywordLocation, "/")+1:]
		if place == "" {
			place = "the body"
		}
		what := "it breaks the rule " + rule
		if slices.Contains([]string{"required", "type", "enum"}, rule) {
			what = e.Reason
		}
		found = append(found, place+": "+what)
	}
	return found
}

var statusAtEnd = regexp.MustCompile(`\d{3}$`)

// Returned is the reply that rdk makes of what a method returned, such as Startup200: the status is at the end of the
// type's name. rdk takes the content type from the document.
func Returned(t testing.TB, reply any) Reply {
	t.Helper()
	value := reflect.ValueOf(reply)
	if value.Kind() != reflect.Struct {
		t.Fatalf("%T is not a reply that rdk generated", reply)
	}
	status, err := strconv.Atoi(statusAtEnd.FindString(value.Type().Name()))
	if err != nil {
		t.Fatalf("%T has no status in its name", reply)
	}
	body := value.FieldByName("Body")
	if !body.IsValid() {
		return Reply{Status: status}
	}
	text, err := json.Marshal(body.Interface())
	if err != nil {
		t.Fatal(err)
	}
	return Reply{Status: status, ContentType: "application/json", Body: string(text)}
}

// EveryCall is the check that no call goes untested. Each function has a test that uses it, with a successful reply to
// each of the function's calls. A call that takes whatever has no call of its own only ever answers 501, so for it
// that counts. The test fails if a call of the document is missing, and if a reply doesn't fit.
func EveryCall(t *testing.T, function string, replies map[string]Reply) {
	t.Helper()
	d, err := load()
	if err != nil {
		t.Fatal(err)
	}
	for _, problem := range d.untested(function, replies) {
		t.Error(problem)
	}
	for operation, reply := range replies {
		Check(t, operation, reply)
	}
}

func (d *document) untested(function string, replies map[string]Reply) []string {
	var found []string
	for operation, c := range d.calls {
		if c.function != function {
			continue
		}
		reply, ok := replies[operation]
		switch {
		case !ok:
			found = append(found, operation+": no test checks a successful reply: give one to apitest.EveryCall")
		case c.catchAll && reply.Status != http.StatusNotImplemented:
			found = append(found, operation+": the status should be 501")
		case !c.catchAll && reply.Status/100 != 2:
			found = append(found, operation+": the reply should be a successful one")
		}
	}
	slices.Sort(found)
	return found
}
