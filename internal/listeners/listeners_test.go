package listeners

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
)

const (
	channels = "/jmail-core-test-live"
	account  = "secretaccount"
)

// events stands in for AppSync Events, and gives the config of a call.
func events(t *testing.T, answer http.HandlerFunc) aws.Config {
	t.Helper()
	server := httptest.NewTLSServer(answer)
	t.Cleanup(server.Close)
	t.Setenv("LIVE_HOST", strings.TrimPrefix(server.URL, "https://"))
	t.Setenv("LIVE_CHANNELS", channels)
	t.Setenv("AWS_REGION", "ap-southeast-2")
	return aws.Config{
		HTTPClient: server.Client(),
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: "made-up", SecretAccessKey: "made-up"}, nil
		}),
	}
}

// Even the threads of the biggest commit are far below the 240 KB that AWS takes for one event.
func TestChanged(t *testing.T) {
	threads := make([]string, 100)
	for i := range threads {
		threads[i] = strings.Repeat(string(rune('a'+i%26)), 26)
	}
	var sent struct {
		Channel string
		Events  []string
	}
	config := events(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Authorization"), "Credential=made-up/") {
			t.Error("the message isn't signed with the credentials of the call")
		}
		if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
			t.Error(err)
		}
		_, _ = io.WriteString(w, `{"failed":[],"successful":[{"identifier":"x","index":0}]}`)
	})
	if err := New(config).Changed(t.Context(), account, threads); err != nil {
		t.Fatal(err)
	}
	if want := Channel(channels, account); sent.Channel != want || want != "/jmail-core-test-live/changes/secretaccount" {
		t.Errorf("it went to %s, and clients listen to %s", sent.Channel, want)
	}
	if len(sent.Events) != 1 || len(sent.Events[0]) > 4096 {
		t.Fatalf("there are %d events, or the first is too long", len(sent.Events))
	}
	var got map[string][]string
	if err := json.Unmarshal([]byte(sent.Events[0]), &got); err != nil || !reflect.DeepEqual(got, map[string][]string{"threads": threads}) {
		t.Errorf("the message is %s", sent.Events[0])
	}
}

// A change of the account's labels has no threads. A client reads a list all the same.
func TestChangedWithNoThreads(t *testing.T) {
	var sent struct{ Events []string }
	config := events(t, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
			t.Error(err)
		}
		_, _ = io.WriteString(w, `{"failed":[],"successful":[{"identifier":"x","index":0}]}`)
	})
	if err := New(config).Changed(t.Context(), account, nil); err != nil {
		t.Fatal(err)
	}
	if len(sent.Events) != 1 || sent.Events[0] != `{"threads":[]}` {
		t.Errorf("the messages are %q", sent.Events)
	}
}

// What goes wrong is logged, so it says nothing of whose change it was or of what.
func TestAnErrorNamesNobody(t *testing.T) {
	const thread = "secretthread"
	refuse := func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write(body)
	}
	hang := func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // or the server doesn't notice that the client has gone
		<-r.Context().Done()
	}
	for name, tc := range map[string]struct {
		answer  http.HandlerFunc
		account string
	}{
		"refused":              {refuse, account},
		"out of time":          {hang, account},
		"no account's ID (_)":  {refuse, "secret_account"},
		"longer than AWS's 50": {refuse, strings.Repeat("secret", 9)},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
			defer cancel()
			err := New(events(t, tc.answer)).Changed(ctx, tc.account, []string{thread})
			if err == nil || strings.Contains(err.Error(), "secret") {
				t.Errorf("the error is %v", err)
			}
		})
	}
	if err := New(aws.Config{}).Changed(t.Context(), account, []string{thread}); err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("without credentials or an address the error is %v", err)
	}
}
