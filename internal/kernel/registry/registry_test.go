package registry

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/madeup/madeuptype"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

func table(t *testing.T) (*dynamotest.Table, *dynamodb.Client) {
	t.Helper()
	server := dynamotest.NewTable(t, dynamotest.Faults{})
	return server, dynamodb.NewFromConfig(server.Config())
}

func manifestOf(name string) contract.Manifest {
	m := madeuptype.Manifest(name)
	m.DetailSchema = name + "/1"
	m.Words["mi"] = map[string]string{contract.PhraseName: "<Hanga>"}
	return m
}

// check fails the test unless this is what the type registered with last.
func check(t *testing.T, client *dynamodb.Client, want contract.Manifest) {
	t.Helper()
	got, err := Read(t.Context(), client, "main", want.Type)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("the manifest is %+v, with the error %v", got, err)
	}
}

func TestTheLastOneIsKept(t *testing.T) {
	_, client := table(t)
	if _, err := Read(t.Context(), client, "main", "madeup"); !errors.Is(err, ErrNotRegistered) {
		t.Errorf("before it registers, the error is %v", err)
	}
	first, other := manifestOf("madeup"), manifestOf("other")
	other.Audience = contract.AudienceAccount
	second := manifestOf("madeup")
	second.Icon, second.Words["en"][contract.PhraseName] = contract.IconEnvelope, "Another name"
	for _, m := range []contract.Manifest{first, other, first, second} { // one of them twice
		if err := Write(t.Context(), client, "main", m); err != nil {
			t.Fatal(err)
		}
		check(t, client, m)
	}
	check(t, client, other)
}

func TestTheAudienceCantChange(t *testing.T) {
	_, client := table(t)
	good := manifestOf("madeup")
	if err := Write(t.Context(), client, "main", good); err != nil {
		t.Fatal(err)
	}
	changed := manifestOf("madeup")
	changed.Audience, changed.Icon = contract.AudienceAccount, contract.IconEnvelope
	if err := Write(t.Context(), client, "main", changed); !errors.Is(err, ErrAudienceChanged) {
		t.Errorf("the error is %v", err)
	}
	check(t, client, good)
}

// Only the first of them decides, however close together they come.
func TestTwoAudiencesAtOnce(t *testing.T) {
	_, client := table(t)
	var group sync.WaitGroup
	errs := map[contract.Audience][]error{contract.AudienceParticipants: make([]error, 8), contract.AudienceAccount: make([]error, 8)}
	for audience, each := range errs {
		for n := range each {
			m := manifestOf("madeup")
			m.Audience = audience
			group.Go(func() { each[n] = Write(t.Context(), client, "main", m) })
		}
	}
	group.Wait()
	kept, err := Read(t.Context(), client, "main", "madeup")
	if err != nil {
		t.Fatal(err)
	}
	for audience, each := range errs {
		for _, err := range each {
			if audience == kept.Audience && err != nil || audience != kept.Audience && !errors.Is(err, ErrAudienceChanged) {
				t.Errorf("%s was kept, and the error for %s is %v", kept.Audience, audience, err)
			}
		}
	}
}

func TestTheRow(t *testing.T) {
	server, client := table(t)
	if err := Write(t.Context(), client, "main", madeuptype.Manifest("madeup")); err != nil {
		t.Fatal(err)
	}
	item, _ := json.Marshal(server.Requests()[0].Body["Item"])
	for _, want := range []string{`"PK":{"S":"MODULES"}`, `"SK":{"S":"madeup"}`, `"audience":{"S":"participants"}`, `"manifest":{"S":"{\"`} {
		if !strings.Contains(string(item), want) {
			t.Errorf("the row has no %s: %s", want, item)
		}
	}
}

// Core may have become stricter since, or be older than the one that wrote it, and the type's mail still has to arrive.
func TestAStoredManifestIsNotCheckedAgain(t *testing.T) {
	_, client := table(t)
	put := func(json string) {
		t.Helper()
		item := key("madeup")
		item["manifest"] = rows.Text(json)
		if _, err := client.PutItem(t.Context(), &dynamodb.PutItemInput{TableName: aws.String("main"), Item: item}); err != nil {
			t.Fatal(err)
		}
	}
	put(`{"type":"madeup","audience":"account","icon":"gone","words":{},"new":{"a":1}}`)
	check(t, client, contract.Manifest{Type: "madeup", Audience: "account", Icon: "gone", Words: map[string]map[string]string{}})
	put(`{`)
	if _, err := Read(t.Context(), client, "main", "madeup"); err == nil || errors.Is(err, ErrNotRegistered) {
		t.Errorf("for what isn't JSON, the error is %v", err)
	}
}

func TestAWSFails(t *testing.T) {
	client := dynamodb.NewFromConfig(dynamotest.New(t, func(dynamotest.Request) (int, string) { return dynamotest.Denied() }).Config())
	if _, err := Read(t.Context(), client, "main", "madeup"); err == nil || errors.Is(err, ErrNotRegistered) {
		t.Errorf("the error of a read is %v", err)
	}
	if err := Write(t.Context(), client, "main", manifestOf("madeup")); err == nil || errors.Is(err, ErrAudienceChanged) {
		t.Errorf("the error of a write is %v", err)
	}
}

// What is written is never longer than what ParseManifest took.
func TestTheBiggestManifestFits(t *testing.T) {
	if contract.MaxManifestBytes > rows.MaxSize*3/4 {
		t.Errorf("a manifest can have %d bytes, which is too near the %d of a row", contract.MaxManifestBytes, rows.MaxSize)
	}
}
