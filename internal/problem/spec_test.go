package problem

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"testing"

	"github.com/jarrod-lowe/jmail-core/rdk-managed/httpapi"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// rdk checks what a method returns against the API's document, but not the errors that are made here.
func TestEveryErrorFitsTheDocument(t *testing.T) {
	raw, err := os.ReadFile("../../rdk-managed/api/api/schemas.json") // rdk makes it from api/openapi.yaml
	if err != nil {
		t.Fatal(err)
	}
	schemas, err := httpapi.Compile(raw)
	if err != nil {
		t.Fatal(err)
	}
	fields := []httpapi.FieldDetail{
		{In: "path", Name: "type"}, {In: "query", Name: "limit"}, {In: "header", Name: "client-version"},
		{In: "body", Name: "/labels/0"},
	}
	fits := func(body any) bool {
		text, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		value, err := jsonschema.UnmarshalJSON(bytes.NewReader(text))
		if err != nil {
			t.Fatal(err)
		}
		return schemas["schema.Error"].Validate(value) == nil
	}
	for _, status := range []int{
		http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusConflict,
		http.StatusInternalServerError, http.StatusNotImplemented,
	} {
		if !fits(Reply(httpapi.Problem{Status: status, Fields: fields}).Body) {
			t.Errorf("the body for the status %d is not what the document says", status)
		}
	}
	if fits(errorReply{errorBody{Kind: "madeUp"}}) {
		t.Error("the document allows a kind of error that there is not")
	}
	if fits(errorReply{errorBody{Kind: "invalidRequest", Fields: []errorField{{In: "cookie", Name: "x"}}}}) {
		t.Error("the document allows a place that there is not")
	}
}
