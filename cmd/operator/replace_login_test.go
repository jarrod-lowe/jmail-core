package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
	"github.com/jarrod-lowe/jmail-core/internal/users"
)

const mainTable = "jmail-core-test-main"

type madeUpLogin struct {
	name, sub, email string
	disabled         bool
}

// lostWorld is SSM, Cognito's user pool and DynamoDB, where Sam is a user whose login is s1.
type lostWorld struct {
	t         *testing.T
	mu        sync.Mutex // held while it answers
	pool      []madeUpLogin
	made      int
	passwords []string
	table     *dynamotest.Table
	fails     string // the operation that AWS refuses
	replies   bool   // whether that is done all the same, with the reply lost
	cfg       aws.Config
	sam       users.Created
}

func newLostWorld(t *testing.T) *lostWorld {
	t.Helper()
	w := &lostWorld{t: t, table: dynamotest.NewTable(t, dynamotest.Faults{})}
	server := httptest.NewServer(w)
	t.Cleanup(server.Close)
	w.cfg = w.table.Config()
	w.cfg.BaseEndpoint = &server.URL
	w.pool = []madeUpLogin{{name: "n1", sub: "s1", email: madeUpEmail}, {name: "n2", sub: "kim1", email: "kim@madeup.example"}}
	w.sam = w.user("s1", "Sam Sample")
	w.user("kim1", "Kim")
	return w
}

func (w *lostWorld) user(sub, name string) users.Created {
	w.t.Helper()
	made, err := users.Create(w.t.Context(), dynamodb.NewFromConfig(w.table.Config()), mainTable,
		users.Login{Issuer: madeUpIssuer, Subject: sub}, name, rows.Settings{Name: name, Language: "en"})
	if err != nil {
		w.t.Fatal(err)
	}
	return made
}

func (w *lostWorld) ServeHTTP(out http.ResponseWriter, r *http.Request) {
	w.mu.Lock()
	defer w.mu.Unlock()
	service, operation, _ := strings.Cut(r.Header.Get("X-Amz-Target"), ".")
	fails := operation == w.fails
	out.Header().Set("Content-Type", "application/x-amz-json-1.1")
	if fails && !w.replies {
		out.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(out, `{"__type":"NotAuthorizedException","message":"`+madeUpEmail+` may not"}`)
		return
	}
	if fails { // the caller only sees that the connection broke
		w.answer(httptest.NewRecorder(), r, service, operation)
		panic(http.ErrAbortHandler)
	}
	w.answer(out, r, service, operation)
}

var filter = regexp.MustCompile(`^(email|sub) = "([^"]*)"$`)

func (w *lostWorld) answer(out http.ResponseWriter, r *http.Request, service, operation string) {
	if strings.HasPrefix(service, "DynamoDB") {
		w.table.ServeHTTP(out, r)
		return
	}
	var in struct {
		Name, UserPoolId, Filter, PaginationToken, Username, TemporaryPassword, MessageAction string
		UserAttributes                                                                        []struct{ Name, Value string }
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		w.t.Error(err)
	}
	if operation != "GetParameter" && in.UserPoolId != "ap-southeast-2_MadeUp" {
		w.t.Errorf("%s is for the pool %q", operation, in.UserPoolId)
	}
	switch operation {
	case "GetParameter":
		_, _ = fmt.Fprintf(out, `{"Parameter":{"Value":%q}}`, madeUpIssuer)
	case "ListUsers":
		if in.PaginationToken == "" { // the first page is empty
			_, _ = io.WriteString(out, `{"Users":[],"PaginationToken":"x"}`)
			return
		}
		parts := filter.FindStringSubmatch(in.Filter)
		if parts == nil {
			w.t.Fatalf("the filter is %s", in.Filter)
		}
		var found []string
		for _, l := range w.pool {
			if parts[1] == byEmail && l.email == parts[2] || parts[1] == bySub && l.sub == parts[2] {
				found = append(found, l.json())
			}
		}
		_, _ = fmt.Fprintf(out, `{"Users":[%s]}`, strings.Join(found, ","))
	case "AdminDeleteUser":
		before := len(w.pool)
		w.pool = slices.DeleteFunc(w.pool, func(l madeUpLogin) bool { return l.name == in.Username })
		if len(w.pool) == before {
			refuse(out, "UserNotFoundException")
			return
		}
		_, _ = io.WriteString(out, `{}`)
	case "AdminCreateUser":
		if slices.ContainsFunc(w.pool, func(l madeUpLogin) bool { return strings.EqualFold(l.email, in.Username) }) {
			refuse(out, "UsernameExistsException")
			return
		}
		if in.MessageAction != "SUPPRESS" || len(in.TemporaryPassword) < 12 || fmt.Sprint(in.UserAttributes) !=
			fmt.Sprintf("[{email %s} {email_verified true}]", in.Username) {
			w.t.Errorf("it makes the login with %s and %v", in.MessageAction, in.UserAttributes)
		}
		w.made++
		w.passwords = append(w.passwords, in.TemporaryPassword)
		made := madeUpLogin{name: fmt.Sprint("new-name", w.made), sub: fmt.Sprint("new-sub", w.made), email: in.Username}
		w.pool = append(w.pool, made)
		_, _ = fmt.Fprintf(out, `{"User":%s}`, made.json())
	default:
		w.t.Errorf("it asked for %s", operation)
		out.WriteHeader(http.StatusBadRequest)
	}
}

func refuse(out http.ResponseWriter, kind string) {
	out.WriteHeader(http.StatusBadRequest)
	_, _ = fmt.Fprintf(out, `{"__type":%q}`, kind)
}

func (l madeUpLogin) json() string {
	return fmt.Sprintf(`{"Username":%q,"Enabled":%t,"Attributes":[{"Name":"sub","Value":%q}]}`, l.name, !l.disabled, l.sub)
}

// replace runs the command, and gives what it says and its error, neither of which may show the address.
func (w *lostWorld) replace(typed string, more ...string) (string, error) {
	w.t.Helper()
	o := outside{
		connect: func(context.Context, string) (aws.Config, error) { return w.cfg, nil },
		in:      strings.NewReader(typed),
	}
	var out strings.Builder
	args := append([]string{"replace-login", "-env", "test", "-login", madeUpEmail, "-user", "", "-dry-run", ""}, more...)
	err := run(w.t.Context(), args, &out, o)
	w.mu.Lock() // an answer that nobody waits for may not be finished
	defer w.mu.Unlock()
	said := out.String()
	if err != nil {
		said += explain(err)
	}
	if strings.Contains(said, madeUpEmail) {
		w.t.Errorf("it shows the address: %s", said)
	}
	return out.String(), err
}

// finished checks that the only login of Sam is the newest one, with the password that it showed, and that Kim has theirs.
func (w *lostWorld) finished(said string) {
	w.t.Helper()
	client := dynamodb.NewFromConfig(w.table.Config())
	sub := fmt.Sprint("new-sub", w.made)
	found, err := users.Find(w.t.Context(), client, mainTable, w.sam.User.ID)
	if err != nil || !slices.Equal(found.Logins, []users.Login{{Issuer: madeUpIssuer, Subject: sub}}) || !slices.Equal(found.Accounts, w.sam.Accounts) {
		w.t.Errorf("Sam is %+v, with the error %v", found, err)
	}
	user, err := users.Of(w.t.Context(), client, mainTable, users.Login{Issuer: madeUpIssuer, Subject: sub})
	if err != nil || user != w.sam.User {
		w.t.Errorf("the new login is of %+v, with the error %v", user, err)
	}
	for _, old := range append([]string{"s1"}, w.olderSubs()...) {
		if _, err := users.Of(w.t.Context(), client, mainTable, users.Login{Issuer: madeUpIssuer, Subject: old}); err != users.ErrNobody { //nolint:errorlint // it isn't wrapped
			w.t.Errorf("the login %s is somebody's: %v", old, err)
		}
	}
	if len(w.pool) != 2 || w.pool[0].sub != "kim1" || w.pool[1].sub != sub {
		w.t.Errorf("the pool has %v", w.pool)
	}
	if strings.Count(said, w.passwords[len(w.passwords)-1]) != 1 || !strings.Contains(said, "Done.") {
		w.t.Errorf("it says %q", said)
	}
}

func (w *lostWorld) olderSubs() []string {
	var older []string
	for i := 1; i < w.made; i++ {
		older = append(older, fmt.Sprint("new-sub", i))
	}
	return older
}

// untouched checks that nothing was removed or made.
func (w *lostWorld) untouched() {
	w.t.Helper()
	found, err := users.Find(w.t.Context(), dynamodb.NewFromConfig(w.table.Config()), mainTable, w.sam.User.ID)
	if err != nil || len(found.Logins) != 1 || found.Logins[0].Subject != "s1" || len(w.pool) < 2 || w.pool[0].sub != "s1" || w.made > 0 {
		w.t.Errorf("Sam is %+v, and the pool has %v", found, w.pool)
	}
}

func TestReplaceLogin(t *testing.T) {
	w := newLostWorld(t)
	said, err := w.replace("test\n")
	if err != nil {
		t.Fatal(err)
	}
	w.finished(said)
	for _, want := range []string{"Sam Sample", w.sam.User.ID, "Accounts: 1", "7 days", "make replace-login ENV=test USER=" + w.sam.User.ID} {
		if !strings.Contains(said, want) {
			t.Errorf("it doesn't say %q: %s", want, said)
		}
	}
	// And once more, as for somebody who loses that one too.
	if said, err = w.replace("test\n"); err != nil {
		t.Fatal(err)
	}
	w.finished(said)
}

// A lost login may have been disabled first, which is wise.
func TestReplaceLoginThatIsDisabled(t *testing.T) {
	w := newLostWorld(t)
	w.pool[0].disabled = true
	said, err := w.replace("test\n")
	if err != nil {
		t.Fatal(err)
	}
	w.finished(said)
}

func TestReplaceLoginAsksFirst(t *testing.T) {
	for name, tc := range map[string]struct {
		typed string
		more  []string
		fails bool
	}{
		"a dry run":         {"test\n", []string{"-dry-run", "1"}, false},
		"nothing typed":     {"", nil, true},
		"another word":      {"yes\n", nil, true},
		"another's name":    {"prod\n", nil, true},
		"without the enter": {"test", nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			w := newLostWorld(t)
			said, err := w.replace(tc.typed, tc.more...)
			if (err != nil) != tc.fails || !strings.Contains(said, w.sam.User.ID) {
				t.Errorf("the error is %v, and it says %q", err, said)
			}
			w.untouched()
		})
	}
}

// Wherever it stops, the command that it shows finishes it.
func TestReplaceLoginCanBeFinished(t *testing.T) {
	for _, operation := range []string{"AdminDeleteUser", "AdminCreateUser", "TransactWriteItems"} {
		for _, done := range []bool{false, true} { // whether AWS did it, with the reply lost
			t.Run(fmt.Sprint(operation, done), func(t *testing.T) {
				w := newLostWorld(t)
				w.fails, w.replies = operation, done
				said, err := w.replace("test\n")
				if err == nil || !strings.Contains(said, "It isn't finished") || strings.Contains(said, "Password") {
					t.Fatalf("the error is %v, and it says %q", err, said)
				}
				w.fails = ""
				_, id, _ := strings.Cut(said, "USER=")
				id, _, _ = strings.Cut(id, " ")
				if said, err = w.replace("test\n", "-user", id); err != nil {
					t.Fatal(err)
				}
				w.finished(said)
			})
		}
	}
}

func TestReplaceLoginRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*lostWorld)
		user   func(*lostWorld) string
		says   string
	}{
		"nobody has the address, and no USER": {
			change: func(w *lostWorld) { w.pool[0].email = "sam2@madeup.example" }, says: "nobody logs in",
		},
		"two have it": {
			change: func(w *lostWorld) { w.pool = append(w.pool, madeUpLogin{name: "n3", sub: "s3", email: madeUpEmail}) },
			says:   "more than one",
		},
		"its login is nobody's, and no USER": {
			change: func(w *lostWorld) {
				w.pool[0].email = ""
				w.pool = append(w.pool, madeUpLogin{name: "n3", sub: "s3", email: madeUpEmail})
			},
			says: "belongs to no user",
		},
		"it is another user's": {
			change: func(w *lostWorld) { w.pool[0].email, w.pool[1].email = "", madeUpEmail },
			user:   func(w *lostWorld) string { return w.sam.User.ID }, says: "another user",
		},
		"USER isn't one": {
			change: func(w *lostWorld) { w.pool[0].email = "" },
			user:   func(*lostWorld) string { return "nobody" }, says: "no such user",
		},
		"Cognito refuses": {change: func(w *lostWorld) { w.fails = "ListUsers" }, says: "AWS answered NotAuthorizedException"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newLostWorld(t)
			tc.change(w)
			id := ""
			if tc.user != nil {
				id = tc.user(w)
			}
			said, err := w.replace("test\n", "-user", id)
			if err == nil || !strings.Contains(explain(err), tc.says) || said != "" {
				t.Errorf("the error is %v, and it says %q", err, said)
			}
			w.untouched()
		})
	}
}

// All the user's logins go: one in the pool with another address too, and one of another provider only here.
func TestReplaceLoginRemovesAll(t *testing.T) {
	w := newLostWorld(t)
	client := dynamodb.NewFromConfig(w.table.Config())
	for _, l := range []users.Login{{Issuer: madeUpIssuer, Subject: "s9"}, {Issuer: "https://other.example", Subject: "o1"}} {
		for _, row := range users.Items(l, w.sam.User, w.sam.Accounts[0]) {
			if _, err := client.PutItem(t.Context(), &dynamodb.PutItemInput{TableName: aws.String(mainTable), Item: row}); err != nil {
				t.Fatal(err)
			}
		}
	}
	w.pool = append(w.pool, madeUpLogin{name: "n9", sub: "s9", email: "sam.old@madeup.example"})
	said, err := w.replace("test\n")
	if err != nil {
		t.Fatal(err)
	}
	w.finished(said)
	if !strings.Contains(said, "3 linked to them, and 2 in the user pool") {
		t.Errorf("it says %q", said)
	}
	for _, l := range []users.Login{{Issuer: madeUpIssuer, Subject: "s9"}, {Issuer: "https://other.example", Subject: "o1"}} {
		if _, err := users.Of(t.Context(), client, mainTable, l); err != users.ErrNobody { //nolint:errorlint // it isn't wrapped
			t.Errorf("a login is still somebody's: %v", err)
		}
	}
}

// With other capitals, Cognito has the address and doesn't find it. The user's own old login goes even so.
func TestReplaceLoginWithOtherCapitals(t *testing.T) {
	w := newLostWorld(t)
	w.pool[0].email = strings.ToUpper(madeUpEmail)
	said, err := w.replace("test\n", "-user", w.sam.User.ID)
	if err != nil {
		t.Fatal(err)
	}
	w.finished(said)
	if !strings.Contains(said, "Nobody logs in with that address now") {
		t.Errorf("it says %q", said)
	}
	w = newLostWorld(t)
	w.pool[0].email = ""
	w.pool = append(w.pool, madeUpLogin{name: "n3", sub: "s3", email: strings.ToUpper(madeUpEmail)})
	if _, err = w.replace("test\n", "-user", w.sam.User.ID); err == nil || !strings.Contains(explain(err), "capitals") {
		t.Errorf("the error is %v", err)
	}
}

func TestReplaceLoginRefusesWrongInput(t *testing.T) {
	for name, more := range map[string][]string{
		"no address":             {"-login", ""},
		"a quote in the address": {"-login", `sam" or "@madeup.example`},
		"not an ID":              {"-user", "Sam Sample"},
		"a dry run that isn't":   {"-dry-run", "yes"},
		"something after it":     {"more"},
	} {
		t.Run(name, func(t *testing.T) {
			args := append([]string{"replace-login", "-env", "test", "-login", madeUpEmail}, more...)
			if err := run(t.Context(), args, &strings.Builder{}, noLogin(t)); err == nil {
				t.Error("there is no error")
			}
		})
	}
}
