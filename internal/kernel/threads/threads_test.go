package threads_test

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/intake"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

func saying(text string) contract.Content {
	return contract.Content{Display: contract.Display{Text: text}, Text: contract.Text{Body: text, Full: text}}
}

func read(t *testing.T, w *threadstest.World, thread string) (threads.Thread, error) {
	t.Helper()
	return readFrom(t, w, thread, "")
}

func readFrom(t *testing.T, w *threadstest.World, thread, before string) (threads.Thread, error) {
	t.Helper()
	return threads.Read(t.Context(), dynamodb.NewFromConfig(w.Config), threadstest.Table, "a1", thread, before)
}

func TestReadGivesAMessageAsItIs(t *testing.T) {
	w := threadstest.New(t, "a1")
	about := &contract.About{Key: "k", Name: "A thing", State: contract.StateBad, Says: "Failed", Link: "https://madeup.example/1"}
	stored := w.Store(saying("Hello"), func(e *contract.Envelope, files *[]intake.File) {
		e.SenderVerified, e.Title = contract.VerifiedYes, "A title"
		e.Participants = []contract.Participant{
			{Role: contract.RoleTo, Address: contract.Address{Kind: "madeup", Value: "me"}},
			{Role: contract.RoleFrom, Address: contract.Address{Kind: "madeup", Value: "someone"}, Name: "Someone", Domains: []string{"madeup.example"}},
		}
		e.DeliveredTo = []string{"me"}
		e.Variables = map[string]any{"suspect": true, "other": "x"}
		e.Hints = contract.Hints{Truncated: true, Lossy: true}
		e.SenderKind, e.About = contract.SenderNotification, about
		f := threadstest.File("p1", "attachment")
		f.Charset = "utf-8"
		*files = append(*files, f)
	})
	thread, err := read(t, w, stored.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	if thread.ID != stored.ThreadID || thread.Subject != "A title" || thread.Seen || thread.Rev == "" || thread.More || len(thread.Messages) != 1 {
		t.Fatalf("the thread is %+v", thread)
	}
	if thread.SenderKind != contract.SenderNotification || !reflect.DeepEqual(thread.About, about) {
		t.Errorf("the thread is of the kind %s, about %+v", thread.SenderKind, thread.About)
	}
	got := thread.Messages[0]
	if got.SenderKind != contract.SenderNotification || !reflect.DeepEqual(got.About, about) {
		t.Errorf("the message is of the kind %s, about %+v", got.SenderKind, got.About)
	}
	version := got.Version()
	if len(version) != 64 {
		t.Errorf("the version is %q", version)
	}
	// What is unexported is checked by TestReadContent.
	files := make([]string, len(got.Files))
	for i, f := range got.Files {
		files[i] = fmt.Sprint(f.ID, " ", f.Role, " ", f.Name, " ", f.MediaType, " ", f.Charset, " ", f.Size)
	}
	if want := []string{"raw raw  text/plain  7", "p1 attachment p1.txt text/plain utf-8 0"}; !slices.Equal(files, want) {
		t.Errorf("the files are %q", files)
	}
	participants := []contract.Participant{
		{Role: contract.RoleFrom, Address: contract.Address{Kind: "madeup", Value: "someone"}, Name: "Someone"},
		{Role: contract.RoleTo, Address: contract.Address{Kind: "madeup", Value: "me"}},
	}
	if got.ID != stored.MessageID || got.Type != "madeup" || got.Direction != contract.DirectionIn || !got.SortAt.Equal(threadstest.At) ||
		got.Title != "A title" || !reflect.DeepEqual(got.Participants, participants) || got.ParticipantCount != 2 ||
		!slices.Equal(got.DeliveredTo, []string{"me"}) || got.Seen || got.SenderVerified != contract.VerifiedYes ||
		!got.Suspect || !got.Truncated || !got.Lossy || got.FileCount != 2 {
		t.Errorf("the message is %+v", got)
	}
	if got.CanChange || !got.EditedAt.IsZero() || got.Vectors != 1 {
		t.Errorf("whether it can change is %t, and it changed at %s and has %d vectors", got.CanChange, got.EditedAt, got.Vectors)
	}
}

func TestReadManyMessages(t *testing.T) {
	for _, count := range []int{50, 51} {
		w := threadstest.New(t, "a1")
		first := w.Store(saying("0"), nil)
		ids := []string{first.MessageID}
		for n := range count - 1 {
			ids = append(ids, w.Store(saying(fmt.Sprint(n)), nil).MessageID)
		}
		w.Join(first.ThreadID, ids...)
		thread, err := read(t, w, first.ThreadID)
		if err != nil {
			t.Fatal(err)
		}
		slices.Reverse(ids)
		var got []string
		for _, m := range thread.Messages {
			got = append(got, m.ID)
		}
		if !slices.Equal(got, ids[:50]) || thread.More != (count > 50) {
			t.Errorf("of %d messages, it gives %d, or in another order, and more is %v", count, len(got), thread.More)
		}
	}
}

// A long thread with several messages at each moment.
func TestReadToTheEnd(t *testing.T) {
	const count = 500
	w := threadstest.New(t, "a1")
	first := w.Store(saying("0"), nil)
	var want []string
	for n := range count {
		id := threadstest.ID(n)
		w.Copy(first.MessageID, id, first.ThreadID, threadstest.At.Add(time.Duration(n/7)*time.Millisecond))
		want = append(want, id)
	}
	w.Remove(rows.MessageInThread("a1", first.ThreadID, first.MessageID, threadstest.At))
	slices.Reverse(want)

	var got []string
	before := ""
	for page := 0; page == 0 || before != ""; page++ {
		thread, err := readFrom(t, w, first.ThreadID, before)
		if err != nil {
			t.Fatal(err)
		}
		if thread.ID != first.ThreadID || thread.Subject != "Made up" || len(thread.Messages) != 50 || thread.More != (page < 9) || thread.More != (thread.Next != "") {
			t.Fatalf("page %d has %d messages, and more is %v", page, len(thread.Messages), thread.More)
		}
		for _, m := range thread.Messages {
			got = append(got, m.ID)
		}
		if thread.More && thread.Messages[49].Cursor() != thread.Next {
			t.Errorf("the last message's cursor is %q, and the page's %q", thread.Messages[49].Cursor(), thread.Next)
		}
		before = thread.Next
	}
	if !slices.Equal(got, want) {
		t.Errorf("it gives %d messages, or not each once and in order", len(got))
	}
}

// The next page goes on from the last message that the thread had, though that isn't there to give.
func TestReadOnAfterAMessageThatHasMoved(t *testing.T) {
	w := threadstest.New(t, "a1")
	first := w.Store(saying("0"), nil)
	ids := []string{first.MessageID}
	for n := range 51 {
		id := threadstest.ID(n)
		w.Copy(first.MessageID, id, first.ThreadID, threadstest.At.Add(time.Duration(n+1)*time.Minute))
		ids = append(ids, id)
	}
	w.Change(ids[2], func(row rows.Item) { row["thread"] = rows.Text("another") })
	page, err := read(t, w, first.ThreadID)
	if err != nil || len(page.Messages) != 49 || !page.More {
		t.Fatalf("the first page has %d messages, and more is %v: %v", len(page.Messages), page.More, err)
	}
	page, err = readFrom(t, w, first.ThreadID, page.Next)
	if err != nil || len(page.Messages) != 2 || page.Messages[0].ID != ids[1] || page.Messages[1].ID != ids[0] || page.More {
		t.Errorf("the second page is %+v: %v", page, err)
	}
}

// Whether each message is seen comes from the thread's row, on every page. One that came since that was read is unseen, and
// one of the account's own is seen.
func TestReadSaysWhichAreRead(t *testing.T) {
	w := threadstest.New(t, "a1")
	first := w.Store(saying("0"), nil)
	ids := []string{first.MessageID}
	for n := range 53 {
		id := threadstest.ID(n)
		w.Copy(first.MessageID, id, first.ThreadID, threadstest.At.Add(time.Duration(n+1)*time.Minute))
		ids = append(ids, id)
	}
	for _, n := range []int{0, 2, 53} {
		w.MarkSeen(ids[n])
	}
	own := rows.MessageInThread("a1", first.ThreadID, ids[50], threadstest.At.Add(50*time.Minute))
	w.Put(own) // with no number
	since := rows.MessageInThread("a1", first.ThreadID, ids[3], threadstest.At.Add(3*time.Minute))
	since["arrived"] = rows.Number(99)
	w.Put(since)
	page, err := read(t, w, first.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	rest, err := readFrom(t, w, first.ThreadID, page.Next)
	if err != nil {
		t.Fatal(err)
	}
	if len(rest.Messages) != 4 || rest.Seen {
		t.Errorf("the second page has %d messages, or the thread is seen", len(rest.Messages))
	}
	for i, m := range slices.Concat(page.Messages, rest.Messages) {
		n := 53 - i
		if want := n == 0 || n == 2 || n == 53 || n == 50; m.Seen != want {
			t.Errorf("whether message %d is seen is %t", n, m.Seen)
		}
	}
}

func TestReadLeavesOutAMessageThatHasMoved(t *testing.T) {
	w := threadstest.New(t, "a1")
	a, b := w.Store(saying("a"), nil), w.Store(saying("b"), nil)
	w.Join(a.ThreadID, a.MessageID, b.MessageID)
	w.Change(b.MessageID, func(row rows.Item) { row["thread"] = rows.Text("another") })
	thread, err := read(t, w, a.ThreadID)
	if err != nil || len(thread.Messages) != 1 || thread.Messages[0].ID != a.MessageID {
		t.Errorf("the messages are %+v: %v", thread.Messages, err)
	}
}

func TestNotFound(t *testing.T) {
	w := threadstest.New(t, "a1")
	if _, err := read(t, w, "nosuchthread"); !errors.Is(err, threads.ErrNotFound) {
		t.Errorf("the thread's error is %v", err)
	}
	if _, err := readFrom(t, w, "nosuchthread", "001798589700123-a"); !errors.Is(err, threads.ErrNotFound) {
		t.Errorf("with a cursor, its error is %v", err)
	}
	_, err := threads.ReadMessage(t.Context(), dynamodb.NewFromConfig(w.Config), threadstest.Table, "a1", "nosuchmessage")
	if !errors.Is(err, threads.ErrNotFound) {
		t.Errorf("the message's error is %v", err)
	}
}

func TestOpened(t *testing.T) {
	for in, want := range map[string][]int{ // s is seen, u unseen, the newest first
		"": nil, "s": {0}, "u": {0}, "sss": {0}, "ssus": {0, 2}, "uuuuuuu": {0, 1, 2, 3, 4}, "suuuuuu": {0, 1, 2, 3, 4},
		// After a dash comes a page that doesn't start with the latest.
		"-": nil, "-s": nil, "-u": {0}, "-ssus": {2}, "-suuuuuu": {1, 2, 3, 4, 5},
	} {
		var messages []threads.Message
		page, isLater := strings.CutPrefix(in, "-")
		for _, c := range page {
			messages = append(messages, threads.Message{Seen: c == 's'})
		}
		if got := threads.Opened(messages, !isLater); !slices.Equal(got, want) {
			t.Errorf("of %q, it opens %v", in, got)
		}
	}
}

func TestReadContent(t *testing.T) {
	w := threadstest.New(t, "a1")
	want := saying("Hello <there>")
	want.Display.HTML, want.Detail, want.DetailSchema = "<p>Hello</p>", []byte(`{"big":12345678901234567890}`), "madeup/1"
	stored := w.Store(want, nil)
	m, err := threads.ReadMessage(t.Context(), dynamodb.NewFromConfig(w.Config), threadstest.Table, "a1", stored.MessageID)
	if err != nil {
		t.Fatal(err)
	}
	files := s3.NewFromConfig(w.Config)
	got, err := threads.ReadContent(t.Context(), files, threadstest.Bucket, "a1", m)
	want.ContractVersion = contract.Version
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("the content is %+v: %v", got, err)
	}

	for name := range maps.Keys(w.Files.Files()) {
		w.Files.Remove(name)
	}
	if _, err := threads.ReadContent(t.Context(), files, threadstest.Bucket, "a1", m); err == nil || strings.Contains(err.Error(), stored.MessageID) {
		t.Errorf("with no file, the error is %v", err)
	}
}

func TestReadsThatFail(t *testing.T) {
	client := dynamodb.NewFromConfig(dynamotest.New(t, func(dynamotest.Request) (int, string) {
		return http.StatusInternalServerError, `{"__type":"InternalServerError"}`
	}).Config())
	if _, err := threads.Read(t.Context(), client, "main", "a1", "t", ""); err == nil || errors.Is(err, threads.ErrNotFound) {
		t.Errorf("the thread's error is %v", err)
	}
	if _, err := threads.ReadMessage(t.Context(), client, "main", "a1", "m"); err == nil || errors.Is(err, threads.ErrNotFound) {
		t.Errorf("the message's error is %v", err)
	}
}

func TestMessageIDs(t *testing.T) {
	w := threadstest.New(t, "a1")
	stored := w.Store(contract.Content{}, nil)
	at := func(n int) time.Time { return threadstest.At.Add(time.Duration(n) * time.Second).Truncate(time.Second) }
	id := threadstest.ID
	for i := range 4 {
		w.Copy(stored.MessageID, id(i+1), stored.ThreadID, threadstest.At.Add(time.Duration(i+1)*time.Second))
	}
	for name, c := range map[string]struct {
		since, before time.Time
		most          int
		want          []string
	}{
		"all":     {time.Time{}, time.Time{}, 9, []string{id(4), id(3), id(2), id(1), stored.MessageID}},
		"some":    {time.Time{}, time.Time{}, 2, []string{id(4), id(3)}},
		"since":   {at(3), time.Time{}, 9, []string{id(4), id(3)}},
		"before":  {time.Time{}, at(2), 9, []string{id(1), stored.MessageID}},
		"between": {at(2), at(4), 9, []string{id(3), id(2)}},
		"none":    {at(9), time.Time{}, 9, nil},
	} {
		got, err := threads.MessageIDs(t.Context(), dynamodb.NewFromConfig(w.Config), threadstest.Table, "a1", stored.ThreadID, c.since, c.before, c.most)
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s: it gives %v, with the error %v", name, got, err)
		}
	}
}
