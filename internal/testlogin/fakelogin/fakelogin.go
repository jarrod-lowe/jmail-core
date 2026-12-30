// Package fakelogin stands in for the parts of AWS that package testlogin uses: SSM, and Cognito with its login pages.
package fakelogin

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/jarrod-lowe/jmail-core/internal/testlogin"
)

const (
	// Token is the one that it gives.
	Token = "made.up.token"
	// Secret is how each secret that it makes starts.
	Secret = "made-up-secret-"

	pool = "ap-southeast-2_MadeUp"
	id   = "madeupapp"
)

// AWS is the stand-in. Its fields say what goes wrong. Change them only before it is used.
type AWS struct {
	Parameters map[string]string // more of SSM's

	Unknown    int           // how many times the login pages don't know a new secret yet
	OtherRun   time.Duration // the age of a secret that another run has, or none if 0
	KeepSecret bool          // no secret can be deleted
	NoLogin    bool          // the pool has no test login
	Refused    string        // the operation of Cognito that AWS refuses
	OnToken    func()        // is called when somebody asks for a token
	LoginURL   string        // what is published, if it isn't the right one

	api, pages *httptest.Server
	mu         sync.Mutex
	asked      int
	made       int
	secrets    map[string]time.Time // by ID, the login's own among them
}

// New makes one.
func New(t testing.TB) *AWS {
	a := &AWS{Parameters: map[string]string{}, secrets: map[string]time.Time{"own": time.Now().Add(-time.Hour)}}
	a.api = httptest.NewServer(http.HandlerFunc(a.answer))
	t.Cleanup(a.api.Close)
	a.pages = httptest.NewTLSServer(http.HandlerFunc(a.token))
	t.Cleanup(a.pages.Close)
	return a
}

// Config is an AWS config for it.
func (a *AWS) Config() aws.Config {
	return aws.Config{
		Region: "ap-southeast-2", BaseEndpoint: &a.api.URL, RetryMaxAttempts: 1,
		Credentials: credentials.NewStaticCredentialsProvider("made-up", "made-up", ""),
	}
}

// Login uses it, and never really waits.
func (a *AWS) Login(cfg aws.Config) testlogin.Login {
	l := testlogin.New(cfg)
	l.HTTP = a.pages.Client().Transport
	waited := time.Duration(0)
	l.Rest = func(ctx context.Context, d time.Duration) error {
		if waited += d; waited > 10*time.Minute { // so that whoever waits for its limit gets there
			return context.DeadlineExceeded
		}
		return ctx.Err()
	}
	return l
}

// Left is how many secrets there are, not counting the login's own.
func (a *AWS) Left() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.secrets) - 1
}

// Made is how many secrets were made.
func (a *AWS) Made() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.made
}

func (a *AWS) answer(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	_, operation, _ := strings.Cut(r.Header.Get("X-Amz-Target"), ".")
	refuse := func(name string) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = fmt.Fprintf(w, `{"__type":%q,"message":"the made-up role may not"}`, name)
	}
	reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	var in struct {
		Name, UserPoolId, ClientId, ClientSecretId string
		Names                                      []string
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		refuse("SerializationException")
		return
	}
	if a.OtherRun > 0 {
		a.secrets["other"], a.OtherRun = time.Now().Add(-a.OtherRun), 0
	}
	if operation == a.Refused {
		refuse("NotAuthorizedException")
		return
	}
	if strings.HasPrefix(operation, "GetParameter") {
		known := map[string]string{
			"/published/test/jmail-core/login/issuer":    "https://issuer.example/" + pool,
			"/published/test/jmail-core/login/login-url": a.pages.URL,
		}
		if a.LoginURL != "" {
			known["/published/test/jmail-core/login/login-url"] = a.LoginURL
		}
		for name, value := range a.Parameters {
			known[name] = value
		}
		if operation == "GetParameter" {
			reply(map[string]any{"Parameter": map[string]string{"Name": in.Name, "Value": known[in.Name]}})
			return
		}
		var found []map[string]string
		for _, name := range in.Names {
			if value, ok := known[name]; ok {
				found = append(found, map[string]string{"Name": name, "Value": value})
			}
		}
		reply(map[string]any{"Parameters": found})
		return
	}
	if in.UserPoolId != pool || operation != "ListUserPoolClients" && in.ClientId != id {
		refuse("ResourceNotFoundException")
		return
	}
	switch operation {
	case "ListUserPoolClients":
		clients := []map[string]string{{"ClientId": "person", "ClientName": "cli"}, {"ClientId": "other", "ClientName": "rdk-test-login-outsider"}}
		if !a.NoLogin {
			clients = append(clients, map[string]string{"ClientId": id, "ClientName": "rdk-test-login-tester"})
		}
		reply(map[string]any{"UserPoolClients": clients})
	case "AddUserPoolClientSecret":
		if len(a.secrets) > 1 {
			refuse("LimitExceededException")
			return
		}
		a.made++
		name := fmt.Sprint("run", a.made)
		a.secrets[name] = time.Now()
		reply(map[string]any{"ClientSecretDescriptor": map[string]string{"ClientSecretId": name, "ClientSecretValue": Secret + name}})
	case "ListUserPoolClientSecrets":
		var list []map[string]any
		for name, at := range a.secrets {
			list = append(list, map[string]any{"ClientSecretId": name, "ClientSecretCreateDate": at.Unix()})
		}
		reply(map[string]any{"ClientSecrets": list})
	case "DeleteUserPoolClientSecret":
		if a.KeepSecret {
			refuse("InternalErrorException")
			return
		}
		delete(a.secrets, in.ClientSecretId)
		reply(map[string]any{})
	default:
		refuse("UnknownOperationException")
	}
}

func (a *AWS) token(w http.ResponseWriter, r *http.Request) {
	if a.OnToken != nil {
		a.OnToken()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.asked++
	user, secret, _ := r.BasicAuth()
	name, ours := strings.CutPrefix(secret, Secret)
	_, there := a.secrets[name]
	if r.URL.Path != "/oauth2/token" || r.FormValue("grant_type") != "client_credentials" || user != id || !ours || !there || a.asked <= a.Unknown {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":"invalid_client"}`)
		return
	}
	_, _ = io.WriteString(w, `{"access_token":"`+Token+`","expires_in":900,"token_type":"Bearer"}`)
}
