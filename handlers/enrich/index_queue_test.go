package enrich

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/queue"
)

// index gives the function a message with this body, and what it logged.
func index(t *testing.T, body string) (lines []map[string]any, err error) {
	t.Helper()
	var happened Happened
	if err := json.Unmarshal([]byte(body), &happened); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&log, nil)))
	defer slog.SetDefault(was)
	handler, err := New(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	err = handler.Index(t.Context(), queue.Message[Happened]{Body: happened})
	for line := range strings.Lines(log.String()) {
		var said map[string]any
		if err := json.Unmarshal([]byte(line), &said); err != nil {
			t.Fatal(err)
		}
		delete(said, "time")
		lines = append(lines, said)
	}
	return lines, err
}

func TestIndexLogsOnlyWhatIsForIt(t *testing.T) {
	lines, err := index(t, `{"account":"secret","commit":"c1","correlationId":"d1","events":[
		{"name":"thread.contentChanged","threadId":"t1"},
		{"name":"message.stored","type":"madeup","messageId":"m1","threadId":"t1"}]}`)
	if err != nil || len(lines) != 1 || len(lines[0]) != 4 || lines[0]["message"] != "m1" || lines[0]["correlation_id"] != "d1" {
		t.Errorf("it logged %v, with the error %v", lines, err)
	}
	if lines, err := index(t, `{"account":"a1","commit":"c1","events":[{"name":"thread.contentChanged"}]}`); err != nil || lines != nil {
		t.Errorf("for another event it logged %v, with the error %v", lines, err)
	}
}

// Trying again won't help, so it ends in the queue of messages that are set aside, with an alarm.
func TestIndexRefusesABodyItCantUse(t *testing.T) {
	const stored = `"events":[{"name":"message.stored","messageId":"m1"}]`
	for name, body := range map[string]string{
		"nothing":       `{}`,
		"no account":    `{"commit":"secret",` + stored + `}`,
		"no commit":     `{"account":"secret",` + stored + `}`,
		"no message ID": `{"account":"secret","commit":"secret","events":[{"name":"message.stored"}]}`,
	} {
		if lines, err := index(t, body); err == nil || lines != nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: it logged %v, with the error %v", name, lines, err)
		}
	}
}

// The three parts that make an event are in three places: what a commit writes, the definition in rdk/main.yaml, and the
// type of the function that gets it. rdk checks none of them against another.
func TestAStoredMessageGivesOneEvent(t *testing.T) {
	w := threadstest.New(t, "a1")
	stored := w.Store(contract.Content{Text: contract.Text{Body: "secret"}}, nil)
	// Another change of the account, which gives no event.
	if err := commit.New(dynamodb.NewFromConfig(w.Config), threadstest.Table, "a1", commit.Nobody).
		Do(t.Context(), func(_ context.Context, tx *commit.Tx) error { tx.Log(nil); return nil }); err != nil {
		t.Fatal(err)
	}
	reply, err := dynamodb.NewFromConfig(w.Config).Scan(t.Context(), &dynamodb.ScanInput{TableName: aws.String(threadstest.Table)})
	if err != nil {
		t.Fatal(err)
	}
	definition := defined(t)
	var events []string
	for _, item := range reply.Items {
		if row := plain(item); definition.wants(t, row) {
			events = append(events, definition.write(t, row))
		}
	}
	if len(events) != 1 {
		t.Fatalf("%d of the %d rows give an event", len(events), len(reply.Items))
	}
	if strings.Contains(events[0], "secret") || strings.Contains(events[0], "Made up") {
		t.Error("the event has some of the content")
	}
	var happened Happened
	decoder := json.NewDecoder(strings.NewReader(events[0]))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&happened); err != nil {
		t.Fatal(err)
	}
	want := Event{Name: "message.stored", Type: "madeup", MessageID: stored.MessageID, ThreadID: stored.ThreadID}
	if happened.Account != "a1" || happened.Commit == "" || happened.CorrelationID != "d1" || !slices.Equal(happened.Events, []Event{want}) {
		t.Errorf("the event is %+v", happened)
	}
	if lines, err := index(t, events[0]); err != nil || len(lines) != 1 || lines[0]["message"] != stored.MessageID {
		t.Errorf("the function logs %v, with the error %v", lines, err)
	}
}

// event is what rdk made of the event in rdk/main.yaml, as far as that uses it.
type event struct {
	Name   string   `json:"event"`
	On     []string `json:"on"`
	Filter struct {
		New map[string]struct {
			Any []struct {
				EndsWith string            `json:"ends_with"`
				HasItem  map[string]string `json:"has_item"`
			} `json:"any"`
		} `json:"new"`
	} `json:"filter"`
	Reshape struct {
		Fields map[string]struct {
			From []string `json:"from"`
		} `json:"fields"`
	} `json:"reshape"`
}

func defined(t *testing.T) event {
	t.Helper()
	data, err := os.ReadFile("../../rdk-managed/table-relay/tables/main.json")
	if err != nil {
		t.Fatal(err)
	}
	var settings struct {
		Events []event `json:"events"`
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		t.Fatal(err)
	}
	for _, e := range settings.Events {
		if e.Name == "message-stored" {
			if !slices.Equal(e.On, []string{"added"}) || len(e.Filter.New) == 0 {
				t.Fatal("it isn't only for some of the rows that are added")
			}
			return e
		}
	}
	t.Fatal("no event is called message-stored")
	return event{}
}

// plain is a row as the event has it, less the kinds of value that no event has.
func plain(item rows.Item) map[string]any {
	row := map[string]any{}
	for name, value := range item {
		row[name] = plainValue(value)
	}
	return row
}

func plainValue(value types.AttributeValue) any {
	switch v := value.(type) {
	case *types.AttributeValueMemberS:
		return v.Value
	case *types.AttributeValueMemberM:
		return plain(v.Value)
	case *types.AttributeValueMemberL:
		list := make([]any, len(v.Value))
		for i, item := range v.Value {
			list[i] = plainValue(item)
		}
		return list
	default:
		return nil
	}
}

func (e event) wants(t *testing.T, row map[string]any) bool {
	t.Helper()
	for name, field := range e.Filter.New {
		if len(field.Any) != 1 {
			t.Fatalf("this test knows only one test for a field, and %s has %d", name, len(field.Any))
		}
		switch test := field.Any[0]; {
		case test.EndsWith != "":
			if value, _ := row[name].(string); !strings.HasSuffix(value, test.EndsWith) {
				return false
			}
		case test.HasItem["S"] != "":
			if list, _ := row[name].([]any); !slices.Contains(list, any(test.HasItem["S"])) {
				return false
			}
		default:
			t.Fatalf("this test doesn't know the test for %s", name)
		}
	}
	return true
}

func (e event) write(t *testing.T, row map[string]any) string {
	t.Helper()
	written := map[string]any{}
	for name, field := range e.Reshape.Fields {
		if len(field.From) != 2 || field.From[0] != "new" || row[field.From[1]] == nil {
			t.Fatalf("the row has nothing for %s", name)
		}
		written[name] = row[field.From[1]]
	}
	data, err := json.Marshal(written)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
