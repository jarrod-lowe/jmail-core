package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

// callOptions are what the person typed. One that is nil wasn't there, which is not the same as an empty one.
type callOptions struct {
	account, body, key *string
}

func (c *callOptions) add(flags *flag.FlagSet) {
	for name, option := range map[string]**string{"account": &c.account, "body": &c.body, "idempotency-key": &c.key} {
		flags.Func(name, "", func(value string) error {
			*option = &value
			return nil
		})
	}
}

// request is one request to the API.
type request struct {
	method string
	path   string // with the query
	body   []byte // nil if there is none
	key    string // to repeat it safely with, for a POST
}

// reply is what the API answered.
type reply struct {
	status int
	body   []byte
}

var (
	methodForm  = regexp.MustCompile(`^[A-Za-z]+$`)
	accountForm = regexp.MustCompile(`^[a-z0-9]{1,64}$`) // as in api/openapi.yaml
	keyForm     = regexp.MustCompile(`^[!-~]+$`)
)

// call sends one request to the API as the person, and prints the reply.
func (o outside) call(ctx context.Context, env string, words []string, options callOptions, out io.Writer) error {
	r, err := o.newRequest(words[0], words[1], options)
	if err != nil {
		return err
	}
	a, err := o.openAPI(ctx, env)
	if err != nil {
		return err
	}
	if !isWhole(r.path) {
		account := ""
		if options.account != nil {
			account = *options.account
		} else if account, err = a.onlyAccount(ctx); err != nil {
			return err
		}
		r.path = "/v1/accounts/" + account + r.path
	}
	answer, err := a.send(ctx, r)
	if err != nil {
		return r.howToRepeat(err)
	}
	if err := o.printReply(out, answer.body); err != nil {
		return r.howToRepeat(fmt.Errorf("the reply couldn't be written: %w", err))
	}
	err = answer.failure()
	if answer.status >= http.StatusInternalServerError {
		return r.howToRepeat(err)
	}
	return err
}

// newRequest checks all that was typed, before anything is asked of anyone. Its errors don't repeat the path or the
// body, as they may be private.
func (o outside) newRequest(method, path string, options callOptions) (request, error) {
	if !methodForm.MatchString(method) {
		return request{}, errors.New("the method has to be a word, such as GET")
	}
	r := request{method: strings.ToUpper(method), path: path}
	if err := checkPath(path); err != nil {
		return request{}, err
	}
	if options.account != nil {
		if isWhole(path) {
			return request{}, errors.New("-account is only for a short path, and not for one that starts with /v1/ or /sys/")
		}
		if !accountForm.MatchString(*options.account) {
			return request{}, errors.New("-account has to be the ID of an account, which has only small letters and digits")
		}
	}
	var err error
	if r.key, err = chooseKey(r.method, options.key); err != nil {
		return request{}, err
	}
	if options.body != nil {
		r.body, err = o.readBody(*options.body)
	}
	return r, err
}

// isWhole says whether a path is used as it is. Any other is short for one of an account.
func isWhole(path string) bool {
	return strings.HasPrefix(path, "/v1/") || strings.HasPrefix(path, "/sys/")
}

// checkPath refuses what could lead to another host, or to another place than it seems.
func checkPath(typed string) error {
	if !strings.HasPrefix(typed, "/") || strings.HasPrefix(typed, "//") {
		return errors.New("the path has to start with one /, such as /v1/startup, with no web address before it")
	}
	if strings.Contains(typed, "#") {
		return errors.New("the path can't have a #. In a query, write it as %23")
	}
	if strings.ContainsFunc(typed, func(r rune) bool { return r <= ' ' || r > '~' || r == '\\' }) {
		return errors.New("the path has a space or another character that has to be written as a percent code, such as %20")
	}
	path, _, _ := strings.Cut(typed, "?")
	path, err := url.PathUnescape(path)
	if err != nil {
		return errors.New("the path has a % with no code after it")
	}
	if strings.ContainsFunc(path, func(r rune) bool { return r < ' ' || r == 0x7f || r == '\\' }) {
		return errors.New("the path has a code for a character that it can't have")
	}
	if slices.ContainsFunc(strings.Split(path, "/"), func(part string) bool { return part == "." || part == ".." }) {
		return errors.New("the path can't have the parts `.` or `..`")
	}
	return nil
}

// chooseKey gives each POST a key, by which core knows a repeat.
func chooseKey(method string, given *string) (string, error) {
	switch {
	case method != http.MethodPost && given != nil:
		return "", errors.New("-idempotency-key is only for POST")
	case method != http.MethodPost:
		return "", nil
	case given == nil:
		return rand.Text(), nil
	case !keyForm.MatchString(*given):
		return "", errors.New("-idempotency-key has to be plain letters, digits and signs, with no spaces")
	}
	return *given, nil
}

// readBody gives the body itself, or what is in the file or the input that is named after an @.
func (o outside) readBody(typed string) ([]byte, error) {
	body := []byte(typed)
	if file, named := strings.CutPrefix(typed, "@"); named {
		var err error
		if file == "-" {
			body, err = io.ReadAll(o.stdin)
		} else {
			body, err = os.ReadFile(file)
		}
		if err != nil {
			return nil, fmt.Errorf("the body can't be read: %w", err)
		}
	}
	if !json.Valid(body) {
		return nil, errors.New("the body isn't valid JSON")
	}
	return body, nil
}

// api is core's API, for one login.
type api struct {
	url   string
	token string // an access token, which is never saved
	http  *http.Client
}

// openAPI renews the login, and gives the API to use with it.
//
// Cognito gives a new refresh token each time, and the old one works for only a minute more. So the new one is saved
// before anything else happens, and no other command may use the old one meanwhile.
func (o outside) openAPI(ctx context.Context, env string) (api, error) {
	unlock, err := o.lock(ctx, env)
	if err != nil {
		return api{}, err
	}
	defer unlock()
	saved, err := savedToken(o.passwords, env)
	if err != nil {
		return api{}, err
	}
	if saved == "" {
		return api{}, fmt.Errorf("you aren't logged in to %s: run `jmail login -env %s`", env, env)
	}
	at, err := o.findAPI(ctx, env)
	if err != nil {
		return api{}, err
	}
	if ctx.Err() != nil {
		return api{}, errStopped
	}
	// From here on Ctrl-C waits until the new token is saved, or the login would be lost.
	access, refresh, err := o.cognito(at).renew(context.WithoutCancel(ctx), saved)
	if errors.Is(err, errLoginEnded) {
		return api{}, fmt.Errorf("your login to %s has ended: run `jmail login -env %s`", env, env)
	}
	if err != nil {
		return api{}, fmt.Errorf("your login to %s couldn't be renewed: %w", env, err)
	}
	if refresh != saved {
		// If this fails the old token isn't put back, as it is spent, and the new one may be there after all.
		if err := saveToken(o.passwords, env, refresh); err != nil {
			// Nobody could end this login later. If this fails too, it ends by itself within 30 days.
			_ = o.cognito(at).revoke(context.WithoutCancel(ctx), refresh)
			return api{}, fmt.Errorf("your renewed login to %s couldn't be saved: %w. Nothing was sent to the API. The login has ended, so run `jmail login -env %s` again", env, err, env)
		}
	}
	if ctx.Err() != nil {
		return api{}, errStopped
	}
	return api{at.APIURL, access, o.client(35 * time.Second)}, nil // AWS gives the API 30
}

// onlyAccount asks core which account is the person's.
func (a api) onlyAccount(ctx context.Context) (string, error) {
	answer, err := a.send(ctx, request{method: http.MethodGet, path: "/v1/startup"})
	if err == nil {
		err = answer.failure()
	}
	if err != nil {
		return "", fmt.Errorf("your account couldn't be looked up: %w", err)
	}
	var startup struct {
		Accounts []struct{ ID, Name string } // not every core gives a name
	}
	if json.Unmarshal(answer.body, &startup) != nil {
		return "", errors.New("your account couldn't be looked up: the API's reply to /v1/startup can't be read")
	}
	switch len(startup.Accounts) {
	case 0:
		return "", errors.New("you have no account")
	case 1:
		id := startup.Accounts[0].ID
		if !accountForm.MatchString(id) {
			return "", errors.New("the API gave an account ID that can't be used")
		}
		return id, nil
	}
	choice := "you have several accounts. Choose one with -account:"
	for _, one := range startup.Accounts {
		choice += strings.TrimRight("\n  "+printable(one.ID)+"  "+printable(one.Name), " ")
	}
	return "", errors.New(choice)
}

// send sends a request, and gives the whole reply.
func (a api) send(ctx context.Context, r request) (reply, error) {
	// A body of nil has to stay one, so that Go sends none.
	var body io.Reader
	if r.body != nil {
		body = bytes.NewReader(r.body)
	}
	to, err := http.NewRequestWithContext(ctx, r.method, a.url+r.path, body)
	if err != nil {
		return reply{}, errors.New("the path can't be used")
	}
	to.Header.Set("Authorization", "Bearer "+a.token)
	if r.body != nil {
		to.Header.Set("Content-Type", "application/json")
	}
	if r.key != "" {
		to.Header.Set("Idempotency-Key", r.key)
	}
	response, err := a.http.Do(to)
	if err != nil {
		return reply{}, errors.New(failure(ctx, "the API", err))
	}
	defer func() { _ = response.Body.Close() }()
	answer, err := io.ReadAll(response.Body)
	if err != nil {
		return reply{}, errors.New(failure(ctx, "the API", err))
	}
	return reply{response.StatusCode, answer}, nil
}

// failure is nil if the API did what it was asked.
func (r reply) failure() error {
	if r.status >= 200 && r.status <= 299 {
		return nil
	}
	says := strings.TrimSpace(fmt.Sprintf("the API answered %d %s", r.status, http.StatusText(r.status)))
	switch r.status {
	case http.StatusUnauthorized:
		says += ": it didn't accept the login"
	case http.StatusForbidden:
		says += ": you may have no account yet"
	}
	return errors.New(says)
}

// howToRepeat adds to an error how to send a POST again, as the API may have done it all the same.
func (r request) howToRepeat(err error) error {
	if r.key == "" {
		return err
	}
	return fmt.Errorf("%w\nIt may have been done all the same. To repeat it safely, run the same command within 24 hours with this added:\n  -idempotency-key %s", err, r.key)
}
