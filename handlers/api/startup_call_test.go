package api

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/labels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	"github.com/jarrod-lowe/jmail-core/internal/madeup/madeuptype"
	"github.com/jarrod-lowe/jmail-core/internal/reranktest"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
	"github.com/jarrod-lowe/jmail-core/internal/titantest"
	"github.com/jarrod-lowe/jmail-core/internal/vectortest"
	calls "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/httpapi"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// member is a caller with these accounts. The credentials for each reach that account's rows only, as AWS
// would have it.
type member struct {
	t        *testing.T
	accounts []string
	open     bool // the limit is broken, and lets everything through
	broken   bool // DynamoDB is down
	noUser   bool // the login belongs to nobody, though it has accounts
	noNames  bool // the accounts are from before accounts had names
	// types has the JSON of each type's manifest, by its name. The credentials for them reach those rows only.
	types   map[string]string
	mu      sync.Mutex
	servers map[string]*dynamotest.Server // by account
}

func (m *member) Accounts() []string { return m.accounts }

func (m *member) OneAccount(_ context.Context, id string) (aws.Config, error) {
	if !m.open && !slices.Contains(m.accounts, id) {
		return aws.Config{}, limits.ErrRefused
	}
	server := dynamotest.New(m.t, func(r dynamotest.Request) (int, string) {
		if m.broken {
			return http.StatusInternalServerError, `{"__type":"InternalServerError"}`
		}
		if !m.open && !strings.HasPrefix(partition(r), "A#"+id+"#") {
			return dynamotest.Denied()
		}
		if r.Operation == "GetItem" {
			name := `,"name":{"S":"Account ` + id + `"}`
			if m.noNames {
				name = ""
			}
			return http.StatusOK, `{"Item":{"PK":{"S":"x"},"SK":{"S":"META"},"language":{"S":"en"}` + name + `}}`
		}
		if r.Operation == "BatchGetItem" {
			return http.StatusOK, `{"Responses":{"jmail-core-test-main":[{"PK":{"S":"A#` + id + `#T#` + madeUpThread + `"},"rev":{"S":"` + madeUpRev + `"},
				"subject":{"S":"Made up"},"preview":{"S":"This is"},"newestIn":{"M":{"senderKind":{"S":"person"}}},"unread":{"BOOL":true},"lastAt":{"N":"1798589700123"},"count":{"N":"3"},"arrived":{"N":"2"},
				"types":{"M":{"madeup":{"N":"1"},"a":{"N":"2"}}},"labels":{"M":{"inbox":{"M":{"by":{"S":"core"},"at":{"N":"1798589700123"}}}}},
				"people":{"L":[{"M":{"kind":{"S":"madeup"},"value":{"S":"a"},"name":{"S":"A"}}},{"M":{"kind":{"S":"madeup"},"value":{"S":"b"}}}]}
			}]},"UnprocessedKeys":{}}`
		}
		if strings.HasPrefix(partition(r), "A#"+id+"#L#") {
			return http.StatusOK, `{"Items":[{"PK":{"S":"x"},"SK":{"S":"001798589700123#` + madeUpThread + `"}}],"Count":1}`
		}
		if strings.HasPrefix(partition(r), "A#"+id+"#MONTH#") {
			return http.StatusOK, `{"Items":[{"total":{"N":"3"},"unread":{"N":"2"}}],"Count":1}`
		}
		if partition(r) == "A#"+id+"#LABELS" {
			return http.StatusOK, `{"Items":[{"PK":{"S":"x"},"SK":{"S":"META"},"rev":{"S":"r"}},
				{"PK":{"S":"x"},"SK":{"S":"` + travel + `"},"name":{"S":"travel"}},
				{"PK":{"S":"x"},"SK":{"S":"lb_aaaaaaaaaaaaaaaaaaaaaaaaaa"},"name":{"S":"Gone"},"deleted":{"N":"1798589700123"}},
				{"PK":{"S":"x"},"SK":{"S":"lb_zzzzzzzzzzzzzzzzzzzzzzzzzz"},"name":{"S":"Shops"}}],"Count":4}`
		}
		return http.StatusOK, `{"Items":[],"Count":0}`
	})
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.servers == nil {
		m.servers = map[string]*dynamotest.Server{}
	}
	m.servers[id] = server
	return server.Config(), nil
}

// NewFiles reach the files of that account only, as StoredFiles do.
func (m *member) NewFiles(ctx context.Context, id string) (aws.Config, error) {
	return m.StoredFiles(ctx, id)
}

// StoredFiles reach the files of that account only, and every account has every file.
func (m *member) StoredFiles(_ context.Context, id string) (aws.Config, error) {
	if !m.open && !slices.Contains(m.accounts, id) {
		return aws.Config{}, limits.ErrRefused
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		folder, listing := "mail/"+id+"/", r.URL.Query().Get("list-type") == "2"
		mine := strings.HasPrefix(r.URL.Path, "/made-up-files/"+folder)
		if listing {
			mine = strings.HasPrefix(r.URL.Query().Get("prefix"), folder)
		}
		w.Header().Set("Content-Type", "application/xml")
		switch {
		case m.broken:
			w.WriteHeader(http.StatusInternalServerError)
		case !m.open && !mine:
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, "<Error><Code>AccessDenied</Code></Error>")
		case listing:
			_, _ = io.WriteString(w, "<ListBucketResult></ListBucketResult>")
		}
	}))
	m.t.Cleanup(server.Close)
	return aws.Config{
		Region: "ap-southeast-2", BaseEndpoint: &server.URL, RetryMaxAttempts: 1,
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: "made-up", SecretAccessKey: "made-up"}, nil
		}),
	}, nil
}

// SearchIndex reaches the indexes of that account only. The account has none yet, and the made-up one has.
func (m *member) SearchIndex(_ context.Context, id string) (aws.Config, error) {
	if !m.open && !slices.Contains(m.accounts, id) {
		return aws.Config{}, limits.ErrRefused
	}
	vectors := vectortest.New(m.t)
	vectors.Make("madeup2-v1", nil)
	vectors.Refuse = func(r vectortest.Request) string {
		switch {
		case m.broken:
			return "InternalServerException"
		case !m.open && !strings.HasPrefix(r.Index(), id+"-"):
			return "AccessDeniedException"
		}
		return ""
	}
	return vectors.Config(), nil
}

func (m *member) Manifests(context.Context) (aws.Config, error) {
	return dynamotest.New(m.t, func(r dynamotest.Request) (int, string) {
		if m.broken || partition(r) != "MODULES" {
			return dynamotest.Denied()
		}
		if r.Operation == "GetItem" {
			key, _ := r.Body["Key"].(map[string]any)
			sk, _ := key["SK"].(map[string]any)
			name, _ := sk["S"].(string)
			one, ok := m.types[name]
			if !ok {
				return http.StatusOK, `{}`
			}
			body, err := json.Marshal(map[string]any{"Item": map[string]any{"manifest": map[string]string{"S": one}}})
			if err != nil {
				m.t.Error(err)
			}
			return http.StatusOK, string(body)
		}
		items := []any{}
		for _, name := range slices.Sorted(maps.Keys(m.types)) {
			items = append(items, map[string]any{
				"PK": map[string]string{"S": "MODULES"}, "SK": map[string]string{"S": name}, "manifest": map[string]string{"S": m.types[name]},
			})
		}
		body, err := json.Marshal(map[string]any{"Items": items, "Count": len(items)})
		if err != nil {
			m.t.Error(err)
		}
		return http.StatusOK, string(body)
	}).Config(), nil
}

// OwnLogin is for the login that claims gives, and for nothing else.
func (m *member) OwnLogin(context.Context) (aws.Config, error) {
	return dynamotest.New(m.t, func(r dynamotest.Request) (int, string) {
		if m.broken || r.Operation != "GetItem" || partition(r) != "LOGIN#"+issuer+"#"+subject || r.Body["ConsistentRead"] != true {
			return dynamotest.Denied()
		}
		if m.noUser {
			return http.StatusOK, `{}`
		}
		return http.StatusOK, `{"Item":{"PK":{"S":"x"},"SK":{"S":"META"},"user":{"S":"u1"},"name":{"S":"Sam Sample"}}}`
	}).Config(), nil
}

// asSubject is a request of the login that claims gives.
func asSubject() calls.StartupRequest {
	return calls.StartupRequest{Caller: httpapi.Login{Issuer: issuer, Subject: subject}}
}

// partition is the partition key that a request is for, or nothing for a scan.
func partition(r dynamotest.Request) string {
	value := r.Body["ExpressionAttributeValues"]
	name := ":pk"
	switch r.Operation {
	case "GetItem":
		value, name = r.Body["Key"], "PK"
	case "BatchGetItem": // the first row's
		tables, _ := r.Body["RequestItems"].(map[string]any)
		ask, _ := tables["jmail-core-test-main"].(map[string]any)
		keys, _ := ask["Keys"].([]any)
		if len(keys) > 0 {
			value, name = keys[0], "PK"
		}
	}
	values, _ := value.(map[string]any)
	key, _ := values[name].(map[string]any)
	text, _ := key["S"].(string)
	return text
}

func newHandler(t testing.TB) *Handler {
	t.Helper()
	t.Setenv("MAIN_TABLE_NAME", "jmail-core-test-main")
	t.Setenv("FILES_BUCKET_NAME", "made-up-files")
	t.Setenv("SEARCH_VECTOR_BUCKET_NAME", "made-up-vectors")
	t.Setenv("EMBED_PROFILE_ARN", titantest.Model)
	t.Setenv("EMBED_REGION", "ap-southeast-2")
	t.Setenv("RERANK_PROFILE_ARN", reranktest.Model)
	t.Setenv("RERANK_REGION", reranktest.Region)
	t.Setenv("LIVE_CHANNELS", "/madeup-live")
	t.Setenv("LIVE_HOST", "events.madeup.example")
	handler, err := New(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	handler.listeners = func(aws.Config) commit.Listeners { return commit.Nobody }
	return handler
}

func TestStartupGivesEachAccountWithItsOwnCredentials(t *testing.T) {
	caller := &member{t: t, accounts: []string{"a1", "a2"}}
	reply, err := newHandler(t).Startup(t.Context(), asSubject(), caller)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := reply.(calls.Startup200)
	if !ok || len(got.Body.Accounts) != 2 {
		t.Fatalf("the reply is %#v", reply)
	}
	if got.Body.User != (calls.User{Id: "u1", Name: "Sam Sample"}) {
		t.Errorf("the user is %+v", got.Body.User)
	}
	for i, id := range caller.accounts {
		account := got.Body.Accounts[i]
		if account.Id != id || account.Name != "Account "+id || account.LiveChannel != "/madeup-live/changes/"+id || account.Language != "en" || account.TimeZone != "Pacific/Auckland" || account.DayStartsAt != 7 || account.Totals.Inbox != (calls.Totals{Total: 3, Unread: 2}) {
			t.Errorf("the account %s is %+v", id, account)
		}
		if !reflect.DeepEqual(account.Inbox, onePage) {
			t.Errorf("the inbox of %s is %+v", id, account.Inbox)
		}
		if want := []calls.LabelName{{Id: "lb_zzzzzzzzzzzzzzzzzzzzzzzzzz", Name: "Shops"}, {Id: travel, Name: "travel"}}; !slices.Equal(account.Labels, want) {
			t.Errorf("the labels of %s are %+v", id, account.Labels)
		}
		var asked []string
		for _, r := range caller.servers[id].Requests() {
			asked = append(asked, partition(r))
		}
		slices.Sort(asked) // some are side by side
		prefix := "A#" + id + "#"
		want := []string{prefix + "L#inbox", prefix + "LABELS", prefix + "STATE", prefix + "T#" + madeUpThread}
		for _, list := range []string{"inbox", "now", "listen", "desk", "think", "day", "unread"} {
			want = append(want, prefix+"MONTH#"+list)
		}
		slices.Sort(want)
		if !slices.Equal(asked, want) {
			t.Errorf("the credentials for %s were used for %q", id, asked)
		}
	}
}

const (
	madeUpThread = "mfrggzdfmztwq2lknnwg23tpob"
	madeUpRev    = "KRUGS4ZANFZSA3LBMRSSA5LQEE"
	travel       = "lb_" + madeUpThread // a label
)

// onePage is what a client gets of the thread that member has in each account.
var onePage = calls.ThreadPage{Threads: []calls.ListedThread{{
	Id: madeUpThread, Rev: madeUpRev, Subject: "Made up", Preview: "This is", SenderKind: "person", Unread: true, Count: 3, Arrived: 2, Place: "inbox",
	LastAt: time.Date(2026, 12, 30, 0, 15, 0, 123e6, time.UTC), Types: []calls.TypeCount{{Type: "a", Count: 2}, {Type: "madeup", Count: 1}},
	Labels: []calls.ThreadLabel{{Id: "inbox", By: "core", At: time.Date(2026, 12, 30, 0, 15, 0, 123e6, time.UTC)}},
	People: []calls.Person{{Kind: "madeup", Value: "a", Name: aws.String("A")}, {Kind: "madeup", Value: "b"}},
}}}

// Each list has its own count, and one that core's data doesn't mark has none.
func TestStartupGivesTheCounts(t *testing.T) {
	w := threadstest.New(t, "a1")
	for list, n := range map[string][2]int64{"inbox": {5, 2}, "desk": {4, 0}, "unread": {2, 2}, "archive": {900, 1}} {
		for i, month := range []time.Time{threadstest.At, threadstest.At.AddDate(-1, 0, 0)} { // 1 is in an earlier month
			row := rows.MonthKey("a1", list, month)
			row["total"], row["unread"] = rows.Number(n[0]-1), rows.Number(n[1])
			if i == 1 {
				row["total"], row["unread"] = rows.Number(1), rows.Number(0)
			}
			w.Put(row)
		}
	}
	reply := send(t, newReader(t, w), getStartup, claims())
	apitest.Check(t, "startup", reply)
	var got struct {
		Accounts []struct {
			Counts []calls.ListCount
			Totals calls.PlaceTotals
		}
	}
	if err := json.Unmarshal([]byte(reply.Body), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Accounts) != 1 {
		t.Fatalf("there are %d accounts", len(got.Accounts))
	}
	want := []calls.ListCount{
		{List: "inbox", Total: 5, Unread: 2}, {List: "now"}, {List: "listen"}, {List: "desk", Total: 4}, {List: "think"}, {List: "day"},
		{List: "unread", Total: 2, Unread: 2},
	}
	if account := got.Accounts[0]; !slices.Equal(account.Counts, want) || account.Totals.Inbox != (calls.Totals{Total: 5, Unread: 2}) {
		t.Errorf("the counts are %+v, and the totals %+v", account.Counts, account.Totals)
	}
}

// twoTypes are registered, and the row of a third can't be read.
func twoTypes(t *testing.T) map[string]string {
	t.Helper()
	private := madeuptype.Manifest("private")
	private.Audience, private.Tone, private.AddressKinds = contract.AudienceAccount, contract.TonePrivate, nil
	private.Words["mi"] = map[string]string{contract.PhraseName: "He mea hanga"}
	types := map[string]string{"broken": "{"}
	for _, m := range []contract.Manifest{private, madeuptype.Manifest("madeup")} {
		data, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		types[m.Type] = string(data)
	}
	return types
}

// The manifest's other fields are not for clients, so all of what startup gives is compared.
func TestStartupGivesTheTypes(t *testing.T) {
	reply := send(t, &member{t: t, accounts: []string{"a1"}, types: twoTypes(t)}, getStartup, claims())
	apitest.Check(t, "startup", reply)
	var got struct {
		Types json.RawMessage
		Words struct {
			Version   string
			Languages []string
		}
	}
	if err := json.Unmarshal([]byte(reply.Body), &got); err != nil {
		t.Fatal(err)
	}
	want := `[{"addressKinds":["madeup"],"audience":"participants","icon":"message","tone":"plain","type":"madeup"},` +
		`{"audience":"account","icon":"message","tone":"private","type":"private"}]`
	if string(got.Types) != want {
		t.Errorf("the types are %s", got.Types)
	}
	if !slices.Equal(got.Words.Languages, []string{"en", "mi"}) {
		t.Errorf("the languages are %q", got.Words.Languages)
	}
}

func TestStartupGivesThePlaces(t *testing.T) {
	reply := send(t, &member{t: t, accounts: []string{"a1", "a2"}}, getStartup, claims())
	apitest.Check(t, "startup", reply)
	var got struct{ Places []calls.Place }
	if err := json.Unmarshal([]byte(reply.Body), &got); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for i, p := range got.Places {
		ids = append(ids, p.Id)
		if p.Order != int64(i+1) || p.Icon == "" || !p.CanMoveTo {
			t.Errorf("a place is %+v", p)
		}
		waits := slices.Contains([]string{"listen", "desk", "think", "day"}, p.Id)
		if waits != (p.Tab != nil) || waits && *p.Tab != "waiting" {
			t.Errorf("the tab of %s isn't as it should be", p.Id)
		}
	}
	if want := []string{"inbox", "now", "listen", "desk", "think", "day", "archive", "trash", "spam"}; !slices.Equal(ids, want) {
		t.Errorf("the places are %q", ids)
	}
}

// A new place is only in core's data: a client gets it, and can list it.
func TestAnotherPlace(t *testing.T) {
	was := labels.BuiltIn
	t.Cleanup(func() { labels.BuiltIn = was })
	labels.BuiltIn = append(slices.Clone(was), labels.Label{ID: "shops", Set: "place", Icon: "cart"})
	caller := &member{t: t, accounts: []string{"a1"}}
	started := send(t, caller, getStartup, claims())
	apitest.Check(t, "startup", started)
	if !strings.Contains(started.Body, `"shops"`) {
		t.Error("startup doesn't give it")
	}
	listed := sendWith(t, caller, getThreads, "list=shops", claims())
	apitest.Check(t, "listThreads", listed)
	if listed.Status != http.StatusOK {
		t.Errorf("the status of its list is %d", listed.Status)
	}
}

func TestStartupRefusesACallerWithNoAccount(t *testing.T) {
	reply, err := newHandler(t).Startup(t.Context(), asSubject(), &member{t: t})
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := reply.(calls.Startup403); !ok || got.Body.Error.Kind != "forbidden" {
		t.Errorf("the reply is %#v", reply)
	}
	apitest.Check(t, "startup", apitest.Returned(t, reply))
}

// Its membership alone doesn't let a login in.
func TestStartupRefusesALoginThatIsNobodys(t *testing.T) {
	reply := send(t, &member{t: t, accounts: []string{"a1"}, noUser: true}, getStartup, claims())
	if reply.Status != http.StatusForbidden || reply.Body != `{"error":{"kind":"forbidden"}}` {
		t.Errorf("the status is %d, not 403, or the body is not core's", reply.Status)
	}
	apitest.Check(t, "startup", reply)
}

func TestStartupOfAnAccountWithNoName(t *testing.T) {
	reply, err := newHandler(t).Startup(t.Context(), asSubject(), &member{t: t, accounts: []string{"a1"}, noNames: true})
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := reply.(calls.Startup200); !ok || got.Body.Accounts[0].Name != "a1" {
		t.Errorf("the reply is %#v", reply)
	}
	apitest.Check(t, "startup", apitest.Returned(t, reply))
}

func TestStartupFailsIfTheRowsCannotBeRead(t *testing.T) {
	caller := &member{t: t, accounts: []string{"a1"}, broken: true}
	if reply, err := newHandler(t).Startup(t.Context(), asSubject(), caller); err == nil {
		t.Errorf("the reply is %#v, and no error", reply)
	}
}

func TestCheckLimits(t *testing.T) {
	const allowed, refused, failed = calls.OutcomeAllowed, calls.OutcomeRefused, calls.OutcomeFailed
	for name, tc := range map[string]struct {
		caller *member
		want   calls.LimitChecks
	}{
		"the limit holds": {
			&member{accounts: []string{"a1"}},
			calls.LimitChecks{OwnRows: allowed, OwnFilesListed: allowed, OwnIndexSearched: allowed, OtherFileAdded: refused, OtherFileRead: refused, OtherFilesListed: refused, OtherIndexSearched: refused, OtherAccount: refused, Directory: refused, Scan: refused, OtherMembership: refused},
		},
		"the limit lets everything through": {
			&member{accounts: []string{"a1"}, open: true},
			calls.LimitChecks{OwnRows: allowed, OwnFilesListed: allowed, OwnIndexSearched: allowed, OtherFileAdded: allowed, OtherFileRead: allowed, OtherFilesListed: allowed, OtherIndexSearched: allowed, OtherAccount: allowed, Directory: allowed, Scan: allowed, OtherMembership: allowed},
		},
		"an error of another kind is not a refusal": {
			&member{accounts: []string{"a1"}, broken: true},
			calls.LimitChecks{OwnRows: failed, OwnFilesListed: failed, OwnIndexSearched: failed, OtherFileAdded: failed, OtherFileRead: failed, OtherFilesListed: failed, OtherIndexSearched: failed, OtherAccount: failed, Directory: failed, Scan: failed, OtherMembership: refused},
		},
	} {
		t.Run(name, func(t *testing.T) {
			tc.caller.t = t
			request := calls.CheckLimitsRequest{Caller: httpapi.Login{Issuer: issuer, Subject: subject}}
			reply, err := newHandler(t).CheckLimits(t.Context(), request, tc.caller)
			if err != nil {
				t.Fatal(err)
			}
			if got, ok := reply.(calls.CheckLimits200); !ok || got.Body != tc.want {
				t.Errorf("the reply is %#v", reply)
			}
			apitest.Check(t, "checkLimits", apitest.Returned(t, reply))
			var asked []string
			for _, r := range tc.caller.servers["a1"].Requests() {
				asked = append(asked, r.Operation+" "+partition(r))
			}
			want := []string{"GetItem A#a1#STATE", "GetItem A#madeup2#STATE", "Query LOGIN#" + issuer + "#" + subject, "Scan "}
			if !slices.Equal(asked, want) {
				t.Errorf("it asked for %q, not %q", asked, want)
			}
		})
	}
}

func TestCheckLimitsRefusesACallerWithNoAccount(t *testing.T) {
	reply, err := newHandler(t).CheckLimits(t.Context(), calls.CheckLimitsRequest{}, &member{t: t})
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := reply.(calls.CheckLimits403); !ok || got.Body.Error.Kind != "forbidden" {
		t.Errorf("the reply is %#v", reply)
	}
	apitest.Check(t, "checkLimits", apitest.Returned(t, reply))
}
