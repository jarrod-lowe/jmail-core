package problem

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/jarrod-lowe/jmail-core/rdk-managed/httpapi"
)

func TestProblem(t *testing.T) {
	for name, tc := range map[string]struct {
		problem httpapi.Problem
		want    string
	}{
		"400 with no fields": {
			httpapi.Problem{Status: http.StatusBadRequest, Title: "Bad Request", Detail: "The body is not valid JSON."},
			`{"error":{"kind":"invalidRequest"}}`,
		},
		"400 names the places, and leaves out the sentences": {
			httpapi.Problem{Status: http.StatusBadRequest, Fields: []httpapi.FieldDetail{
				{In: "query", Name: "limit", Detail: "must be a number"},
				{In: "body", Name: "/labels/0", Detail: "must be a string"},
			}},
			`{"error":{"kind":"invalidRequest","fields":[{"in":"query","name":"limit"},{"in":"body","name":"/labels/0"}]}}`,
		},
		"403": {
			httpapi.Problem{Status: http.StatusForbidden, Detail: "The caller is not allowed to make this call."},
			`{"error":{"kind":"forbidden"}}`,
		},
		"404": {
			httpapi.Problem{Status: http.StatusNotFound, Detail: "There is no such call."},
			`{"error":{"kind":"notFound"}}`,
		},
		"409":     {httpapi.Problem{Status: http.StatusConflict}, `{"error":{"kind":"conflict"}}`},
		"500":     {httpapi.Problem{Status: http.StatusInternalServerError}, `{"error":{"kind":"serverFail"}}`},
		"501":     {httpapi.Problem{Status: http.StatusNotImplemented}, `{"error":{"kind":"serverFail"}}`},
		"unknown": {httpapi.Problem{Status: http.StatusTeapot}, `{"error":{"kind":"serverFail"}}`},
	} {
		t.Run(name, func(t *testing.T) {
			reply := Reply(tc.problem)
			if reply.ContentType != "application/json" {
				t.Errorf("the content type is %q", reply.ContentType)
			}
			body, err := json.Marshal(reply.Body)
			if err != nil {
				t.Fatal(err)
			}
			if string(body) != tc.want {
				t.Errorf("the body is %s, not %s", body, tc.want)
			}
		})
	}
}
