package clients

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/apitest"
)

func TestGetClient(t *testing.T) {
	const live = `"live":{"url":"wss://live.madeup.example/event/realtime","host":"events.madeup.example"},`
	const login = live + `"login":{"issuer":"https://issuer.madeup.example/pool","pages":"https://login.madeup.example",`
	for name, want := range map[string]string{
		"web":       `{"client":"web","api":"https://api.madeup.example",` + login + `"clientId":"madeupweb","scopes":["openid","madeup/api"]}}`,
		"cli":       `{"client":"cli","api":"https://api.madeup.example",` + login + `"clientId":"madeupcli","scopes":["openid","madeup/api","madeup/unused"]}}`,
		"two-words": `{"client":"two-words","api":"https://api.madeup.example",` + login + `"clientId":"madeuptwo","scopes":["openid"]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			reply := ask(t, name, map[string]string{"host": host})
			if reply.Status != http.StatusOK || !sameJSON(t, reply.Body, want) {
				t.Errorf("the reply is %d, %s, and not %s", reply.Status, reply.Body, want)
			}
		})
	}
}

// sameJSON compares two texts as JSON, in which the order of the fields means nothing.
func sameJSON(t *testing.T, a, b string) bool {
	t.Helper()
	var values [2]any
	for i, text := range []string{a, b} {
		if err := json.Unmarshal([]byte(text), &values[i]); err != nil {
			t.Fatal(err)
		}
	}
	return reflect.DeepEqual(values[0], values[1])
}

func TestGetClientOfAnUnknownName(t *testing.T) {
	reply := ask(t, "nobody", map[string]string{"host": host})
	if reply.Status != http.StatusNotFound || reply.Body != `{"error":{"kind":"notFound"}}` {
		t.Errorf("the reply is %d, %s", reply.Status, reply.Body)
	}
	apitest.Check(t, "getClient", reply)
}

// The host comes from outside, so nothing but the name of a host may get into the reply.
func TestGetClientWithAHostThatIsNone(t *testing.T) {
	for name, tc := range map[string]struct {
		headers map[string]string
		status  int
	}{
		"missing":      {nil, http.StatusInternalServerError},
		"empty":        {map[string]string{"host": ""}, http.StatusBadRequest},
		"with a path":  {map[string]string{"host": host + "/path"}, http.StatusBadRequest},
		"with a user":  {map[string]string{"host": "someone@" + host}, http.StatusBadRequest},
		"with a quote": {map[string]string{"host": host + `"`}, http.StatusBadRequest},
		"too long":     {map[string]string{"host": strings.Repeat("a", 254)}, http.StatusBadRequest},
	} {
		t.Run(name, func(t *testing.T) {
			reply := ask(t, "web", tc.headers)
			if reply.Status != tc.status || strings.Contains(reply.Body, "https://") {
				t.Errorf("the reply is %d, %s", reply.Status, reply.Body)
			}
			apitest.Check(t, "getClient", reply)
		})
	}
}
