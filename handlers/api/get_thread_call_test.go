package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/intake"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	calls "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// reader is a caller with the account a1 of a world. As with AWS, its credentials for rows don't reach files, nor the
// other way round.
type reader struct {
	*member
	world *threadstest.World
}

func newReader(t *testing.T, w *threadstest.World) *reader {
	return &reader{&member{t: t, accounts: []string{"a1"}}, w}
}

func (r *reader) OneAccount(_ context.Context, id string) (aws.Config, error) {
	return r.only(id, true)
}

func (r *reader) StoredFiles(_ context.Context, id string) (aws.Config, error) {
	return r.only(id, false)
}

func (r *reader) NewFiles(_ context.Context, id string) (aws.Config, error) {
	return r.only(id, false)
}

func (r *reader) only(id string, rows bool) (aws.Config, error) {
	if id != "a1" {
		return aws.Config{}, limits.ErrRefused
	}
	to, err := url.Parse(*r.world.Config.BaseEndpoint)
	if err != nil {
		return aws.Config{}, err
	}
	proxy := &httputil.ReverseProxy{Rewrite: func(p *httputil.ProxyRequest) { p.SetURL(to) }}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if (request.Header.Get("X-Amz-Target") != "") != rows {
			status, body := dynamotest.Denied()
			http.Error(w, body, status)
			return
		}
		// Without this, the proxy can still be sending the request when the answer starts, and then breaks off a long one.
		body, err := io.ReadAll(request.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		request.Body = io.NopCloser(bytes.NewReader(body))
		proxy.ServeHTTP(w, request)
	}))
	r.t.Cleanup(server.Close)
	config := r.world.Config.Copy()
	config.BaseEndpoint = &server.URL
	return config, nil
}

func saying(text, html string) contract.Content {
	return contract.Content{Display: contract.Display{Text: text, HTML: html}, Text: contract.Text{Body: "for core", Full: "for core"}}
}

func threadOf(t *testing.T, w *threadstest.World, thread, query string) calls.ReadThread {
	t.Helper()
	reply := sendTo(t, newReader(t, w), getThread, map[string]string{"acct": "a1", "thread": thread}, query, claims())
	apitest.Check(t, "getThread", reply)
	if reply.Status != http.StatusOK {
		t.Fatalf("the status is %d", reply.Status)
	}
	if size := sentSize(t, reply.Body); size > maxThreadReply {
		t.Errorf("AWS gets %d bytes", size)
	}
	var got calls.ReadThread
	if err := json.Unmarshal([]byte(reply.Body), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

// sentSize is how much a function with this reply gives to AWS.
func sentSize(t *testing.T, body string) int {
	t.Helper()
	var sent strings.Builder
	encoder := json.NewEncoder(&sent) // as the library for Lambda does it
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(events.APIGatewayV2HTTPResponse{StatusCode: http.StatusOK, Body: body}); err != nil {
		t.Fatal(err)
	}
	return sent.Len()
}

// The step's own "done when": a thread and its text in one call.
func TestGetThreadWithItsText(t *testing.T) {
	w := threadstest.New(t, "a1")
	content := saying("Hello <there>", "<p>Hello</p>")
	content.Detail, content.DetailSchema = []byte(`{"big":12345678901234567890,"in":{"a":[1]}}`), "madeup/1"
	stored := w.Store(content, func(e *contract.Envelope, files *[]intake.File) {
		e.Participants = []contract.Participant{{Role: contract.RoleFrom, Address: contract.Address{Kind: "madeup", Value: "someone"}, Name: "Someone"}}
		*files = append(*files, threadstest.File("p1", "attachment"))
	})
	got := threadOf(t, w, stored.ThreadID, "content=auto")
	if got.Thread.Id != stored.ThreadID || got.More || len(got.Messages) != 1 {
		t.Fatalf("the thread is %+v", got)
	}
	m := got.Messages[0]
	if m.Id != stored.MessageID || len(m.Participants) != 1 || *m.Participants[0].Name != "Someone" || len(m.Files) != 2 ||
		m.Files[0].Name != nil || *m.Files[1].Name != "p1.txt" {
		t.Errorf("the message is %+v", m)
	}
	body := m.Content.Body
	if body == nil || m.Content.LeftOut != nil || body.Text != "Hello <there>" || *body.Html != "<p>Hello</p>" || *body.DetailSchema != "madeup/1" ||
		string(body.Detail["big"]) != "12345678901234567890" || body.Cut != nil {
		t.Errorf("the body is %+v", body)
	}
	if m = threadOf(t, w, stored.ThreadID, "").Messages[0]; m.Content.Body != nil || m.Content.LeftOut != nil {
		t.Error("the body comes without being asked for")
	}
}

// A client is told who sent it and what it is about, on the message and on its thread, in each call that gives those.
func TestWhoSentItAndWhatItIsAbout(t *testing.T) {
	link := "https://madeup.example/thing"
	for name, c := range map[string]struct {
		kind  contract.SenderKind
		about *contract.About
		want  string
	}{
		"nothing says": {"", nil, `{"senderKind":"unknown"}`},
		"a person":     {contract.SenderPerson, nil, `{"senderKind":"person"}`},
		"with the least": {contract.SenderNotification, &contract.About{Key: "k", Name: "A thing", State: contract.StateNone},
			`{"senderKind":"notification","about":{"key":"k","name":"A thing","state":"none"}}`},
		"with everything": {contract.SenderNotification, &contract.About{Key: "k", Name: "A thing", State: contract.StateBad, Says: "Failed", Link: link},
			`{"senderKind":"notification","about":{"key":"k","name":"A thing","state":"bad","says":"Failed","link":"` + link + `"}}`},
	} {
		t.Run(name, func(t *testing.T) {
			w := threadstest.New(t, "a1")
			stored := w.Store(saying("Hello", ""), func(e *contract.Envelope, _ *[]intake.File) { e.SenderKind, e.About = c.kind, c.about })
			type sender struct {
				SenderKind any `json:"senderKind"`
				About      any `json:"about,omitempty"`
			}
			var thread struct {
				Thread   sender
				Messages []sender
			}
			var list struct{ Threads []sender }
			for call, into := range map[string]any{"getThread": &thread, "listThreads": &list} {
				route, path, query := getThread, map[string]string{"acct": "a1", "thread": stored.ThreadID}, ""
				if call == "listThreads" {
					route, path, query = getThreads, map[string]string{"acct": "a1"}, "list=inbox"
				}
				reply := sendTo(t, newReader(t, w), route, path, query, claims())
				apitest.Check(t, call, reply)
				if err := json.Unmarshal([]byte(reply.Body), into); err != nil {
					t.Fatal(err)
				}
			}
			for where, got := range map[string][]sender{"thread": {thread.Thread}, "messages": thread.Messages, "list": list.Threads} {
				if written, err := json.Marshal(got); err != nil || !sameJSON(t, string(written), "["+c.want+"]") {
					t.Errorf("in the %s, it is %s: %v", where, written, err)
				}
			}
		})
	}
}

// longestThread has the longest of everything that a stranger can write in it, in characters that take the most room.
func longestThread() lists.Thread {
	long := func(n int) string { return strings.Repeat("<", n) }
	thread := lists.Thread{
		ID: madeUpThread, Rev: madeUpRev, Subject: long(1000), Preview: long(500), LastAt: threadstest.At, Place: "inbox",
		SenderKind: contract.SenderOrganisation, Types: map[string]int64{}, Timer: &lists.Timer{At: threadstest.At, By: strings.Repeat("r", 40), Values: map[string]any{}},
		About: &contract.About{Key: long(1000), Name: long(500), State: contract.StateWaiting, Says: long(200), Link: "https://" + long(2040)},
	}
	for range 5 {
		thread.People = append(thread.People, lists.Person{Kind: strings.Repeat("k", 32), Value: long(1000), Name: long(500)})
	}
	for n := range lists.MaxTimerValues {
		thread.Timer.Values[strings.Repeat("v", 39)+strconv.Itoa(n)] = long(lists.MaxTimerTexts / lists.MaxTimerValues)
	}
	for range 11 { // the most that a person or a rule can put on, and its place
		thread.Labels = append(thread.Labels, lists.Label{ID: travel, By: strings.Repeat("r", 40), At: threadstest.At})
	}
	return thread
}

func TestAPageOfTheLongestThreadsFits(t *testing.T) {
	thread := longestThread()
	page := lists.Page{More: true, Next: "001798589700123-" + madeUpThread}
	for range 50 {
		page.Threads = append(page.Threads, thread)
	}
	size, about := sizeOf(threadPage(page)), sizeOf(aboutOf(thread.About))
	t.Logf("AWS gets %d bytes, of which %d are what the threads are about", size, 50*about)
	if size > maxContentReply {
		t.Errorf("AWS gets %d bytes, and takes 6 MB", size)
	}
}

func TestGetThreadGivesTheBodiesThatAreNeeded(t *testing.T) {
	w := threadstest.New(t, "a1")
	first := w.Store(saying("0", ""), nil)
	ids := []string{first.MessageID}
	for _, text := range []string{"1", "2", "3"} {
		ids = append(ids, w.Store(saying(text, ""), nil).MessageID)
	}
	w.Join(first.ThreadID, ids...)
	w.MarkRead(ids[3])
	w.MarkRead(ids[1])
	var with []string
	for _, m := range threadOf(t, w, first.ThreadID, "content=auto").Messages {
		if m.Content.Body != nil {
			with = append(with, m.Content.Body.Text)
		}
	}
	if got := strings.Join(with, " "); got != "3 2 0" {
		t.Errorf("the bodies are of %s", got)
	}
}

// The latest message of the thread isn't on an older page, so a read one there has no body.
func TestGetThreadGivesTheUnreadBodiesOfAnOlderPage(t *testing.T) {
	w := threadstest.New(t, "a1")
	first, second := w.Store(saying("0", ""), nil), w.Store(saying("1", ""), nil)
	w.Join(first.ThreadID, first.MessageID, second.MessageID)
	ids := []string{first.MessageID, second.MessageID}
	for n := range 51 { // these have no files, so the test fails if it needs their bodies
		id := threadstest.ID(n)
		w.Copy(first.MessageID, id, first.ThreadID, threadstest.At.Add(time.Duration(n+2)*time.Minute))
		ids = append(ids, id)
	}
	w.MarkRead(ids[2])
	w.MarkRead(ids[0])
	page := threadOf(t, w, first.ThreadID, "")
	page = threadOf(t, w, first.ThreadID, "content=auto&before="+string(*page.Next))
	if len(page.Messages) != 3 || page.More || page.Next != nil {
		t.Fatalf("it gives %d messages, and more is %v", len(page.Messages), page.More)
	}
	for i, m := range page.Messages {
		if hasBody := m.Content.Body != nil; hasBody != (i == 1) {
			t.Errorf("whether message %d has a body is %v", i, hasBody)
		}
	}
}

// One that is too long doesn't keep out those after it.
func TestGetThreadLeavesOutWhatDoesNotFit(t *testing.T) {
	w := threadstest.New(t, "a1")
	small := w.Store(saying("small", ""), nil)
	big := w.Store(saying("", strings.Repeat("<", 900_000)), nil)
	last := w.Store(saying("last", ""), nil)
	w.Join(small.ThreadID, small.MessageID, big.MessageID, last.MessageID)
	got := threadOf(t, w, small.ThreadID, "content=auto").Messages
	if len(got) != 3 || got[0].Content.Body == nil || got[2].Content.Body == nil {
		t.Fatal("a body that fits isn't there")
	}
	if got[1].Content.Body != nil || got[1].Content.LeftOut == nil || !*got[1].Content.LeftOut {
		t.Error("the body that doesn't fit isn't marked as left out")
	}
}

// The rows alone can be too much, as strangers write what is in them.
func TestGetThreadGivesFewerMessagesIfTheyAreHuge(t *testing.T) {
	w := threadstest.New(t, "a1")
	huge := func(e *contract.Envelope, _ *[]intake.File) {
		for range 100 {
			e.Participants = append(e.Participants, contract.Participant{
				Role: contract.RoleTo, Address: contract.Address{Kind: "madeup", Value: strings.Repeat("<", 1000)}, Name: strings.Repeat("&", 300),
			})
		}
	}
	first := w.Store(saying("0", ""), huge)
	ids := []string{first.MessageID}
	for range 4 {
		ids = append(ids, w.Store(saying("more", ""), huge).MessageID)
	}
	w.Join(first.ThreadID, ids...)
	got := threadOf(t, w, first.ThreadID, "content=auto")
	if n := len(got.Messages); n == 0 || n == 5 || !got.More || got.Messages[0].Id != ids[4] {
		t.Errorf("it gives %d messages, and more is %v", n, got.More)
	}

	// The next page starts with the first one that didn't fit.
	slices.Reverse(ids)
	var all []string
	for {
		for _, m := range got.Messages {
			all = append(all, m.Id)
		}
		if got.More != (got.Next != nil) {
			t.Fatalf("more is %v, and the cursor is %v", got.More, got.Next)
		}
		if !got.More {
			break
		}
		got = threadOf(t, w, first.ThreadID, "before="+string(*got.Next))
	}
	if !slices.Equal(all, ids) {
		t.Errorf("all the pages have %q, not %q", all, ids)
	}
}

func TestGetThreadThatIsNotThere(t *testing.T) {
	w := threadstest.New(t, "a1")
	stored := w.Store(saying("Hello", ""), nil)
	for name, path := range map[string]map[string]string{
		"no such thread":  {"acct": "a1", "thread": madeUpThread},
		"another account": {"acct": "a2", "thread": stored.ThreadID},
	} {
		reply := sendTo(t, newReader(t, w), getThread, path, "content=auto", claims())
		if reply.Status != http.StatusNotFound || reply.Body != `{"error":{"kind":"notFound"}}` {
			t.Errorf("%s: the reply is %d %s", name, reply.Status, reply.Body)
		}
		apitest.Check(t, "getThread", reply)
	}
}

func TestGetThreadRefusesAnUnknownContent(t *testing.T) {
	if reply := sendWith(t, newReader(t, threadstest.New(t, "a1")), getThread, "content=all", claims()); reply.Status != http.StatusBadRequest {
		t.Errorf("the status is %d, not 400", reply.Status)
	}
}

func TestGetThreadFailsIfItCannotBeRead(t *testing.T) {
	w := threadstest.New(t, "a1")
	stored := w.Store(saying("Hello", ""), nil)
	path := map[string]string{"acct": "a1", "thread": stored.ThreadID}
	for name := range w.Files.Files() {
		w.Files.Remove(name)
	}
	for name, caller := range map[string]limits.Limits{
		"no rows": &member{t: t, accounts: []string{"a1"}, broken: true}, "no files": newReader(t, w),
	} {
		reply := sendTo(t, caller, getThread, path, "content=auto", claims())
		if reply.Status != http.StatusInternalServerError {
			t.Errorf("%s: the status is %d, not 500", name, reply.Status)
		}
		apitest.Check(t, "getThread", reply)
	}
}
