package apitest

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const jsonType = "application/json"

func loaded(t *testing.T) *document {
	t.Helper()
	d, err := load()
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestCheckFindsWhatIsWrong(t *testing.T) {
	const startup, words, limits, resolve = "startup", "words", "checkLimits", "resolveAddresses"
	const rest = `,"user":{"id":"u1","name":"Sam"},"places":[],"types":[],"words":{"version":"ba7816bf8f01cfea","languages":["en"]},"defaultRules":{"version":"ba7816bf8f01cfea"},"ruleParts":{"version":"ba7816bf8f01cfea"}}` // of startup's reply, after the accounts
	for name, tc := range map[string]struct {
		operation string
		reply     Reply
		want      string // in what is found, or nothing if the reply is right
	}{
		"right":                        {startup, Reply{Status: 200, ContentType: jsonType, Body: `{"accounts":[{"id":"a1","name":"Made up","language":"en","timeZone":"Pacific/Auckland","dayStartsAt":7,"liveChannel":"/made-up/changes/a1","counts":[],"totals":{"inbox":{"total":0,"unseen":0}},"inbox":{"threads":[],"more":false},"labels":[],"types":[]}]` + rest}, ""},
		"right, with nothing left out": {resolve, Reply{Status: 200, ContentType: jsonType, Body: `{}`}, ""},
		"right, with no body":          {"putMadeUpRows", Reply{Status: 204, ContentType: "", Body: ""}, ""},
		"right, with a charset":        {startup, Reply{Status: 200, ContentType: jsonType + "; charset=utf-8", Body: `{"accounts":[]` + rest}, ""},
		"a right error":                {startup, Reply{Status: 403, ContentType: jsonType, Body: `{"error":{"kind":"forbidden"}}`}, ""},

		"names that only we choose":    {words, Reply{Status: 200, ContentType: jsonType, Body: `{"lang":"en","version":"ba7816bf8f01cfea","core":{"a.b":"c"},"types":{"a":{"b":"c"}}}`}, ""},
		"a phrase that is no text":     {words, Reply{Status: 200, ContentType: jsonType, Body: `{"lang":"en","version":"ba7816bf8f01cfea","core":{},"types":{"a":{"b":1}}}`}, "types"},
		"a field too many beside them": {words, Reply{Status: 200, ContentType: jsonType, Body: `{"lang":"en","version":"ba7816bf8f01cfea","core":{},"types":{},"more":1}`}, "more"},
		"no such call":                 {"noSuchCall", Reply{Status: 200, ContentType: jsonType, Body: `{}`}, "no such call"},
		"a status it can't give":       {startup, Reply{Status: 404, ContentType: jsonType, Body: `{"error":{"kind":"notFound"}}`}, "404"},
		"the wrong content type":       {startup, Reply{Status: 200, ContentType: "text/plain", Body: `{"accounts":[]` + rest}, "text/plain"},
		"the wrong type":               {startup, Reply{Status: 200, ContentType: jsonType, Body: `{"accounts":[{"id":5,"name":"Made up","language":"en","timeZone":"Pacific/Auckland","dayStartsAt":7,"liveChannel":"/made-up/changes/a1","counts":[],"totals":{"inbox":{"total":0,"unseen":0}},"inbox":{"threads":[],"more":false},"labels":[],"types":[]}]` + rest}, "id"},
		"free fields in a detail":      {"getContent", Reply{Status: 200, ContentType: jsonType, CacheControl: "no-store", Body: `{"text":"","detail":{"a":{"b":[1]}},"detailSchema":"a/1"}`}, ""},
		"a missing header":             {"getContent", Reply{Status: 200, ContentType: jsonType, Body: `{"text":""}`}, "Cache-Control"},
		"the wrong header":             {"getContent", Reply{Status: 200, ContentType: jsonType, CacheControl: "public", Body: `{"text":""}`}, "const"},
		"a limit that is reached":      {"search", Reply{Status: 429, ContentType: jsonType, RetryAfter: "3600", Body: `{"error":{"kind":"rateLimited"}}`}, ""},
		"AWS's own 429":                {"search", Reply{Status: 429, ContentType: jsonType, Body: `{"message":"Too Many Requests"}`}, ""},
		"a wait that is too long":      {"search", Reply{Status: 429, ContentType: jsonType, RetryAfter: "3601", Body: `{"error":{"kind":"rateLimited"}}`}, "maximum"},
		"another kind of error":        {"search", Reply{Status: 429, ContentType: jsonType, Body: `{"error":{"kind":"forbidden"}}`}, "kind"},
		"a missing field":              {startup, Reply{Status: 200, ContentType: jsonType, Body: `{}`}, "accounts"},
		"a field too many":             {startup, Reply{Status: 200, ContentType: jsonType, Body: `{"more":1,"accounts":[]` + rest}, "more"},
		"a field too many inside":      {startup, Reply{Status: 200, ContentType: jsonType, Body: `{"accounts":[{"id":"a1","name":"Made up","language":"en","timeZone":"Pacific/Auckland","dayStartsAt":7,"liveChannel":"/made-up/changes/a1","much":1,"counts":[],"totals":{"inbox":{"total":0,"unseen":0}},"inbox":{"threads":[],"more":false},"labels":[],"types":[]}]` + rest}, "much"},
		"no user":                      {startup, Reply{Status: 200, ContentType: jsonType, Body: `{"accounts":[],"places":[],"types":[],"words":{"version":"ba7816bf8f01cfea","languages":["en"]},"defaultRules":{"version":"ba7816bf8f01cfea"},"ruleParts":{"version":"ba7816bf8f01cfea"}}`}, "user"},
		"an account with no name":      {startup, Reply{Status: 200, ContentType: jsonType, Body: `{"accounts":[{"id":"a1","name":"","language":"en","timeZone":"Pacific/Auckland","dayStartsAt":7,"liveChannel":"/made-up/changes/a1","counts":[],"totals":{"inbox":{"total":0,"unseen":0}},"inbox":{"threads":[],"more":false},"labels":[],"types":[]}]` + rest}, "name"},
		"a field too many in a type":   {startup, Reply{Status: 200, ContentType: jsonType, Body: `{"user":{"id":"u1","name":"Sam"},"accounts":[],"places":[],"types":[{"type":"a","icon":"b","tone":"c","audience":"d","summarise":true}],"words":{"version":"ba7816bf8f01cfea","languages":[]},"defaultRules":{"version":"ba7816bf8f01cfea"},"ruleParts":{"version":"ba7816bf8f01cfea"}}`}, "summarise"},
		"a field too many in an error": {startup, Reply{Status: 403, ContentType: jsonType, Body: `{"error":{"kind":"forbidden","more":1}}`}, "more"},
		"an optional field misspelt":   {resolve, Reply{Status: 200, ContentType: jsonType, Body: `{"acount":"a1"}`}, "acount"},
		"not one of the values":        {limits, Reply{Status: 200, ContentType: jsonType, Body: `{"ownRows":"maybe","ownFilesListed":"allowed","otherFileRead":"refused","otherFilesListed":"refused","otherAccount":"refused","directory":"refused","scan":"refused","otherMembership":"refused"}`}, "ownRows"},
		"an unknown kind of error":     {startup, Reply{Status: 403, ContentType: jsonType, Body: `{"error":{"kind":"madeUp"}}`}, "kind"},
		"no body":                      {startup, Reply{Status: 200, ContentType: jsonType, Body: ""}, "missing"},
		"not JSON":                     {startup, Reply{Status: 200, ContentType: jsonType, Body: `{`}, " "},
		"a body on a 204":              {"putMadeUpRows", Reply{Status: 204, ContentType: jsonType, Body: `{}`}, "no body"},
	} {
		t.Run(name, func(t *testing.T) {
			got := strings.Join(loaded(t).problems(tc.operation, tc.reply), "\n")
			if (got == "") != (tc.want == "") || !strings.Contains(got, tc.want) {
				t.Errorf("it found %q", got)
			}
		})
	}
}

// Anyone can read the pipeline's log.
func TestNoValueIsShown(t *testing.T) {
	const secret = "s3cret"
	for name, reply := range map[string]Reply{
		"the wrong type":         {Status: 200, ContentType: jsonType, Body: `{"accounts":"` + secret + `"}`},
		"not one of the values":  {Status: 403, ContentType: jsonType, Body: `{"error":{"kind":"` + secret + `"}}`},
		"a field too many":       {Status: 200, ContentType: jsonType, Body: `{"accounts":[],"more":"` + secret + `"}`},
		"not JSON":               {Status: 200, ContentType: jsonType, Body: secret},
		"half JSON":              {Status: 200, ContentType: jsonType, Body: `{"accounts":"` + secret},
		"a status it can't give": {Status: 404, ContentType: jsonType, Body: `"` + secret + `"`},
	} {
		t.Run(name, func(t *testing.T) {
			got := strings.Join(loaded(t).problems("startup", reply), "\n")
			if got == "" || strings.Contains(got, secret) {
				t.Errorf("it found %q", got)
			}
		})
	}
}

func TestReturned(t *testing.T) {
	type Startup200 struct{ Body map[string]int }
	type Put204 struct{}
	if got := Returned(t, Startup200{map[string]int{"a": 1}}); got != (Reply{Status: 200, ContentType: jsonType, Body: `{"a":1}`}) {
		t.Errorf("the reply is %v", got)
	}
	if got := Returned(t, Put204{}); got != (Reply{Status: 204}) {
		t.Errorf("the reply is %v", got)
	}
}

func TestEveryCallFindsTheUntested(t *testing.T) {
	right := func() map[string]Reply {
		return map[string]Reply{
			"startup": {Status: http.StatusOK}, "search": {Status: http.StatusOK}, "words": {Status: http.StatusOK}, "listThreads": {Status: http.StatusOK},
			"getThread": {Status: http.StatusOK}, "getContent": {Status: http.StatusOK},
			"linkFiles": {Status: http.StatusOK}, "modifyThreads": {Status: http.StatusOK}, "modifyMessages": {Status: http.StatusOK}, "createMessage": {Status: http.StatusOK}, "changeMessage": {Status: http.StatusOK}, "listRules": {Status: http.StatusOK}, "listDefaultRules": {Status: http.StatusOK}, "listRuleParts": {Status: http.StatusOK}, "checkLimits": {Status: http.StatusOK},
			"listLabels": {Status: http.StatusOK}, "createLabel": {Status: http.StatusOK}, "renameLabel": {Status: http.StatusOK},
			"deleteLabel": {Status: http.StatusNoContent}, "restoreLabel": {Status: http.StatusOK},
			"createRule": {Status: http.StatusOK}, "changeRule": {Status: http.StatusOK}, "deleteRule": {Status: http.StatusOK},
			"listContacts": {Status: http.StatusOK}, "createContact": {Status: http.StatusOK}, "changeContact": {Status: http.StatusOK},
			"deleteContact": {Status: http.StatusOK}, "findContact": {Status: http.StatusOK},
		}
	}
	for name, tc := range map[string]struct {
		change func(map[string]Reply)
		want   string
	}{
		"none":           {func(map[string]Reply) {}, ""},
		"one is missing": {func(r map[string]Reply) { delete(r, "startup") }, "startup: no test"},
		"only an error":  {func(r map[string]Reply) { r["startup"] = Reply{Status: 403} }, "startup: the reply should be"},
	} {
		t.Run(name, func(t *testing.T) {
			replies := right()
			tc.change(replies)
			got := strings.Join(loaded(t).untested("api", replies), "\n")
			if (got == "") != (tc.want == "") || !strings.Contains(got, tc.want) {
				t.Errorf("it found %q", got)
			}
		})
	}
}

// Without this, nobody would notice that a new function has no test that uses EveryCall.
func TestEveryFunctionUsesEveryCall(t *testing.T) {
	functions := map[string]bool{}
	for _, c := range loaded(t).calls {
		functions[c.function] = true
	}
	for function := range functions {
		files, err := filepath.Glob(filepath.Join("../../handlers", function, "*_test.go"))
		if err != nil {
			t.Fatal(err)
		}
		used := false
		for _, file := range files {
			text, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			used = used || strings.Contains(string(text), `apitest.EveryCall(t, "`+function+`"`)
		}
		if !used {
			t.Errorf("no test in handlers/%s calls apitest.EveryCall(t, %q, ...)", function, function)
		}
	}
}
