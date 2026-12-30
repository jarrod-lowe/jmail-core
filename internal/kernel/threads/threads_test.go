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
	return threads.Read(t.Context(), dynamodb.NewFromConfig(w.Config), threadstest.Table, "a1", thread)
}

func TestReadGivesAMessageAsItIs(t *testing.T) {
	w := threadstest.New(t, "a1")
	stored := w.Store(saying("Hello"), func(e *contract.Envelope, files *[]intake.File) {
		e.SenderVerified, e.Title = contract.VerifiedYes, "A title"
		e.Participants = []contract.Participant{
			{Role: contract.RoleTo, Address: contract.Address{Kind: "madeup", Value: "me"}},
			{Role: contract.RoleFrom, Address: contract.Address{Kind: "madeup", Value: "someone"}, Name: "Someone", Domains: []string{"madeup.example"}},
		}
		e.DeliveredTo = []string{"me"}
		e.Variables = map[string]any{"suspect": true, "other": "x"}
		e.Hints = contract.Hints{Truncated: true, Lossy: true}
		f := threadstest.File("p1", "attachment")
		f.Charset = "utf-8"
		*files = append(*files, f)
	})
	thread, err := read(t, w, stored.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	if thread.ID != stored.ThreadID || thread.Subject != "A title" || !thread.Unread || thread.Rev == "" || thread.More || len(thread.Messages) != 1 {
		t.Fatalf("the thread is %+v", thread)
	}
	got := thread.Messages[0]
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
		!slices.Equal(got.DeliveredTo, []string{"me"}) || got.Read || got.SenderVerified != contract.VerifiedYes ||
		!got.Suspect || !got.Truncated || !got.Lossy || got.FileCount != 2 {
		t.Errorf("the message is %+v", got)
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
	_, err := threads.ReadMessage(t.Context(), dynamodb.NewFromConfig(w.Config), threadstest.Table, "a1", "nosuchmessage")
	if !errors.Is(err, threads.ErrNotFound) {
		t.Errorf("the message's error is %v", err)
	}
}

func TestOpened(t *testing.T) {
	for in, want := range map[string][]int{ // r is read, u unread, the newest first
		"": nil, "r": {0}, "u": {0}, "rrr": {0}, "rrur": {0, 2}, "uuuuuuu": {0, 1, 2, 3, 4}, "ruuuuuu": {0, 1, 2, 3, 4},
	} {
		var messages []threads.Message
		for _, c := range in {
			messages = append(messages, threads.Message{Read: c == 'r'})
		}
		if got := threads.Opened(messages); !slices.Equal(got, want) {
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
	if _, err := threads.Read(t.Context(), client, "main", "a1", "t"); err == nil || errors.Is(err, threads.ErrNotFound) {
		t.Errorf("the thread's error is %v", err)
	}
	if _, err := threads.ReadMessage(t.Context(), client, "main", "a1", "m"); err == nil || errors.Is(err, threads.ErrNotFound) {
		t.Errorf("the message's error is %v", err)
	}
}
