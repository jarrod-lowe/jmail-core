package typekit_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/typekit"
	"github.com/jarrod-lowe/jmail-core/typekit/fakecore"
)

const account = "account1"

var owned = contract.Address{Kind: "sample", Value: "private@sample.example"}

// start gives a client whose type is registered.
func start(t *testing.T) (*fakecore.Core, *typekit.Client) {
	t.Helper()
	core, client := unregistered(t)
	if err := client.Register(t.Context(), manifest()); err != nil {
		t.Fatal(err)
	}
	return core, client
}

func unregistered(t *testing.T) (*fakecore.Core, *typekit.Client) {
	t.Helper()
	core := fakecore.New(t)
	core.Claim(account, owned)
	client, err := typekit.New(core.URL, "sample", core.Config())
	if err != nil {
		t.Fatal(err)
	}
	return core, client
}

func manifest() contract.Manifest {
	return contract.Manifest{
		Type: "sample", ContractVersion: contract.Version, Icon: contract.IconMessage, Tone: contract.TonePlain,
		Audience: contract.AudienceParticipants,
		Words: map[string]map[string]string{"en": {
			contract.PhraseName: "Sample", contract.PhraseCount: "{count, plural, one {# sample} other {# samples}}",
		}},
	}
}

func message() typekit.Message {
	return typekit.Message{
		Envelope: contract.Envelope{
			DedupeKey: "private-key", DeliveryID: "d1", Direction: contract.DirectionIn,
			SortAt:         time.Date(2026, 12, 30, 13, 15, 0, 0, time.FixedZone("NZDT", 13*60*60)),
			SenderVerified: contract.VerifiedUnknown, Title: "private title", DeliveredTo: []string{owned.Value},
		},
		Content: contract.Content{
			Display: contract.Display{Text: "private text"},
			Text:    contract.Text{Body: "private text", Full: "private text"},
		},
		Files: []typekit.File{
			{ID: "raw", Role: contract.FileRaw, MediaType: "text/plain", Charset: "utf-8", Data: []byte("private raw")},
			{ID: "p1", Role: contract.FileAttachment, Name: "private.bin", Data: []byte{0, 1, 2}},
			{ID: "p2", Role: contract.FileAttachment, Name: "empty.txt", MediaType: "text/plain"},
		},
	}
}

func TestResolve(t *testing.T) {
	_, client := start(t)
	other := contract.Address{Kind: "sample", Value: "nobody@sample.example"}
	for name, tc := range map[string]struct {
		addresses []contract.Address
		want      string
	}{
		"the second is owned": {[]contract.Address{other, owned}, account},
		"nobody's":            {[]contract.Address{other}, ""},
	} {
		got, found, err := client.Resolve(t.Context(), tc.addresses)
		if err != nil || got != tc.want || found != (tc.want != "") {
			t.Errorf("%s: it gave %q, %t and the error %v", name, got, found, err)
		}
	}
	if _, _, err := client.Resolve(t.Context(), nil); !typekit.Hopeless(err) {
		t.Errorf("no addresses: the error is %v", err)
	}
}

func TestStore(t *testing.T) {
	core, client := start(t)
	m := message()
	stored, err := client.Store(t.Context(), account, m)
	if err != nil {
		t.Fatal(err)
	}
	messages := core.Messages()
	if len(messages) != 1 {
		t.Fatalf("there are %d messages", len(messages))
	}
	got := messages[0]
	if stored.MessageID != got.MessageID || stored.ThreadID != got.ThreadID || got.ThreadID == "" {
		t.Error("the IDs aren't those of the message")
	}
	if got.Type != "sample" || got.Account != account || got.Envelope.Title != m.Envelope.Title ||
		got.Envelope.ContractVersion != contract.Version || !got.Envelope.SortAt.Equal(m.Envelope.SortAt) {
		t.Errorf("the message is %+v", got)
	}
	want := m.Content
	want.ContractVersion = contract.Version
	if !reflect.DeepEqual(got.Content, want) {
		t.Errorf("the content is %+v", got.Content)
	}
	if want := []contract.File{
		{ID: "raw", Role: contract.FileRaw}, {ID: "p1", Role: contract.FileAttachment, Name: "private.bin"},
		{ID: "p2", Role: contract.FileAttachment, Name: "empty.txt"},
	}; !reflect.DeepEqual(got.Envelope.Files, want) {
		t.Errorf("the envelope's files are %+v", got.Envelope.Files)
	}
	for id, want := range map[string]fakecore.File{
		"raw": {MediaType: "text/plain", Charset: "utf-8", Data: []byte("private raw")},
		"p1":  {MediaType: "application/octet-stream", Data: []byte{0, 1, 2}},
		"p2":  {MediaType: "text/plain", Data: []byte{}},
	} {
		if !reflect.DeepEqual(got.Files[id], want) {
			t.Errorf("%s is %+v", id, got.Files[id])
		}
	}
	if m.Content.ContractVersion != 0 || m.Envelope.Files != nil {
		t.Error("it changed the caller's message")
	}
}

func TestStoreAgain(t *testing.T) {
	core, client := start(t)
	m := message()
	first, err := client.Store(t.Context(), account, m)
	if err != nil {
		t.Fatal(err)
	}
	uploads := core.Requests(typekit.CallUpload)
	for _, delivery := range []string{"d1", "d2"} {
		m.Envelope.DeliveryID = delivery
		if again, err := client.Store(t.Context(), account, m); err != nil || again != first {
			t.Errorf("%s: it gave another answer, or the error %v", delivery, err)
		}
	}
	if n := core.Requests(typekit.CallUpload); n != uploads {
		t.Errorf("it uploaded %d files again", n-uploads)
	}
	if got := core.Messages(); len(got) != 1 || len(got[0].Deliveries) != 2 {
		t.Error("it isn't one message with two deliveries")
	}
}

// Whatever breaks for a moment, the message is stored once.
func TestStoreCarriesOn(t *testing.T) {
	for name, tc := range map[string]struct {
		call     typekit.Call
		statuses []int
		prepares int
	}{
		"core is down for prepare":        {typekit.CallPrepare, []int{503, 500}, 3},
		"AWS has too many requests":       {typekit.CallPrepare, []int{429}, 2},
		"the answer to prepare is lost":   {typekit.CallPrepare, []int{fakecore.Lost}, 2},
		"S3 is down":                      {typekit.CallUpload, []int{503, 500}, 1},
		"the answer to an upload is lost": {typekit.CallUpload, []int{fakecore.Lost}, 1},
		"the same file is on its way":     {typekit.CallUpload, []int{409}, 1},
		"a link no longer works":          {typekit.CallUpload, []int{403}, 2},
		"core is down for commit":         {typekit.CallCommit, []int{502, 504}, 1},
		"the answer to commit is lost":    {typekit.CallCommit, []int{fakecore.Lost, fakecore.Lost}, 1},
		"a conflict, twice":               {typekit.CallCommit, []int{409, 409}, 3},
	} {
		t.Run(name, func(t *testing.T) {
			core, client := start(t)
			core.Fail(tc.call, tc.statuses...)
			if _, err := client.Store(t.Context(), account, message()); err != nil {
				t.Fatal(err)
			}
			if n := len(core.Messages()); n != 1 {
				t.Errorf("there are %d messages", n)
			}
			if n := core.Requests(typekit.CallPrepare); n != tc.prepares {
				t.Errorf("it prepared the message %d times, not %d", n, tc.prepares)
			}
		})
	}
}

func TestStoreGivesUp(t *testing.T) {
	for name, tc := range map[string]struct {
		call     typekit.Call
		status   int
		requests int
		hopeless bool
		kind     typekit.Kind
	}{
		"core stays down":         {typekit.CallPrepare, 500, 3, false, typekit.KindServerFail},
		"the connection breaks":   {typekit.CallCommit, fakecore.Lost, 3, false, ""},
		"conflicts go on":         {typekit.CallCommit, 409, 3, false, typekit.KindConflict},
		"core refuses the values": {typekit.CallCommit, 400, 1, true, typekit.KindInvalidRequest},
		"the role may not":        {typekit.CallPrepare, 403, 1, false, ""},
		"there is no such call":   {typekit.CallPrepare, 404, 1, false, ""},
		"S3 finds the file wrong": {typekit.CallUpload, 400, 0, false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			core, client := start(t)
			for range 20 {
				core.Fail(tc.call, tc.status)
			}
			_, err := client.Store(t.Context(), account, message())
			e, ok := errors.AsType[*typekit.Error](err)
			if !ok {
				t.Fatalf("the error is %v", err)
			}
			if e.Call != tc.call || e.Status != max(tc.status, 0) || e.Kind != tc.kind || typekit.Hopeless(err) != tc.hopeless {
				t.Errorf("the error is %+v, and hopeless is %t", e, typekit.Hopeless(err))
			}
			if n := core.Requests(tc.call); tc.requests != 0 && n != tc.requests {
				t.Errorf("there were %d requests, not %d", n, tc.requests)
			}
			safe(t, err, core)
		})
	}
}

func TestStoreForNoAccount(t *testing.T) {
	core, client := start(t)
	_, err := client.Store(t.Context(), "nobody", message())
	if e, ok := errors.AsType[*typekit.Error](err); !ok || e.Kind != typekit.KindNotFound || !typekit.Hopeless(err) {
		t.Errorf("the error is %v", err)
	}
	safe(t, err, core)
}

// Nothing is sent, as core would only refuse it.
func TestStoreChecksFirst(t *testing.T) {
	for name, change := range map[string]func(*typekit.Message){
		"no dedupe key":           func(m *typekit.Message) { m.Envelope.DedupeKey = "" },
		"two files with one ID":   func(m *typekit.Message) { m.Files[1].ID = "raw" },
		"a file called content":   func(m *typekit.Message) { m.Files[1].ID = "content" },
		"content.json is too big": func(m *typekit.Message) { m.Content.Text.Full = strings.Repeat("a", contract.MaxContentBytes) },
		"text that isn't UTF-8":   func(m *typekit.Message) { m.Content.Text.Body = "private \xff" },
	} {
		t.Run(name, func(t *testing.T) {
			core, client := start(t)
			m := message()
			change(&m)
			_, err := client.Store(t.Context(), account, m)
			if _, ok := errors.AsType[*contract.Error](err); !ok || !typekit.Hopeless(err) {
				t.Errorf("the error is %v", err)
			}
			if core.Requests(typekit.CallPrepare) != 0 {
				t.Error("it asked core")
			}
			safe(t, err, core)
		})
	}
}

func TestStoreStopsWithItsContext(t *testing.T) {
	core, client := start(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := client.Store(ctx, account, message())
	if !errors.Is(err, context.Canceled) || typekit.Hopeless(err) {
		t.Errorf("the error is %v", err)
	}
	safe(t, err, core)
}

// Every way that a connection can fail has the address in Go's own error.
func TestNoAnswerNamesNoHost(t *testing.T) {
	core := fakecore.New(t)
	gone := httptest.NewServer(nil)
	gone.Close()
	for _, address := range []string{gone.URL, "https://private.invalid"} {
		client, err := typekit.New(address, "sample", core.Config())
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = client.Resolve(t.Context(), []contract.Address{owned})
		if err == nil || typekit.Hopeless(err) {
			t.Errorf("the error is %v", err)
		}
		safe(t, err, core)
		if strings.Contains(fmt.Sprint(err), strings.TrimPrefix(address, "http://")) {
			t.Error("the error has the address")
		}
	}
}

// A redirect could take the message anywhere.
func TestRedirectsAreNotFollowed(t *testing.T) {
	followed := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		followed = followed || r.URL.Path == "/elsewhere"
		http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	client, err := typekit.New(server.URL, "sample", fakecore.New(t).Config())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := client.Resolve(t.Context(), []contract.Address{owned}); err == nil || followed {
		t.Errorf("the error is %v", err)
	}
}

func TestNew(t *testing.T) {
	good := fakecore.New(t).Config()
	for name, tc := range map[string]struct {
		address, kind string
		config        aws.Config
		ok            bool
	}{
		"good":           {"https://api.example/", "sample", good, true},
		"no https":       {"http://api.example", "sample", good, false},
		"no address":     {"", "sample", good, false},
		"a query":        {"https://api.example?a=b", "sample", good, false},
		"a wrong type":   {"https://api.example", "sample/other", good, false},
		"no Region":      {"https://api.example", "sample", aws.Config{Credentials: good.Credentials}, false},
		"no credentials": {"https://api.example", "sample", aws.Config{Region: "ap-southeast-2"}, false},
	} {
		if _, err := typekit.New(tc.address, tc.kind, tc.config); (err == nil) != tc.ok {
			t.Errorf("%s: the error is %v", name, err)
		}
	}
}

// safe fails the test if the error says anything of the message, or where it goes.
func safe(t *testing.T, err error, core *fakecore.Core) {
	t.Helper()
	for _, secret := range []string{"private", account, "nobody", strings.TrimPrefix(core.URL, "http://"), "/upload/"} {
		if strings.Contains(fmt.Sprint(err), secret) {
			t.Errorf("the error has %q: %v", secret, err)
		}
	}
}
