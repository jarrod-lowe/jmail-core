// These are the tests of listRuleParts, a call of the API core. The pipeline runs them against each environment after it has
// deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
package smoke_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

// askRuleParts asks with this If-None-Match, if it isn't empty, and checks what may be kept of the answer.
func askRuleParts(t *testing.T, language, has string) *deploytest.Reply {
	t.Helper()
	request := smoke.CoreListRulePartsRequest{Query: url.Values{"lang": {language}}}
	if has != "" {
		request.Header = http.Header{"If-None-Match": {has}}
	}
	reply := loggedIn(t).ListRuleParts(request)
	reply.Answered()
	fits(t, "listRuleParts", reply)
	return reply
}

// This needs no made-up rows, and so no account.
func TestCoreListRuleParts(t *testing.T) {
	reply := askRuleParts(t, "en", "")
	is(t, "list what a rule can be made of", reply, http.StatusOK)
	var got struct {
		Version string
		Events  []struct {
			ID               string
			Modules, Actions []string
		}
		Modules []struct{ ID, Name string }
	}
	reply.JSON(&got)
	if len(got.Events) == 0 || got.Events[0].ID != "message.arrives" || len(got.Modules) == 0 || got.Modules[0].Name == "" {
		t.Error("it has no event or no module, or a module has no name")
	}
	for i, event := range []string{"message.arrives", "message.saved", "time.comes", "thread.moved"} {
		if len(got.Events) != 4 || got.Events[i].ID != event || len(got.Events[i].Modules) == 0 || len(got.Events[i].Actions) == 0 {
			t.Errorf("nothing can be used for %s", event)
		}
	}
	tag := reply.Header.Get("ETag")
	if tag != `"`+got.Version+`"` {
		t.Error("the ETag isn't the version")
	}
	again := askRuleParts(t, "en", tag)
	is(t, "ask whether it is current", again, http.StatusNotModified)
	if len(again.Body) != 0 || again.Header.Get("ETag") != tag {
		t.Error("the answer that it is current has a body, or another ETag")
	}
	is(t, "ask with an old one", askRuleParts(t, "en", `"0000000000000000"`), http.StatusOK)
}

func TestCoreRulePartsHaveTheVersionThatStartupGives(t *testing.T) {
	beMember(t)
	var got struct{ Version string }
	reply := askRuleParts(t, "mi", "")
	reply.JSON(&got)
	if started := startup(t).RuleParts.Version; got.Version == "" || got.Version != started {
		t.Error("the version isn't the one that startup gives")
	}
}

// A page needs this only if it keeps the answer itself. A browser that does sends the header without asking.
func TestCoreLetsTheWebAppsPageAskWhetherItIsCurrent(t *testing.T) {
	page := webApp(t)
	soon(t, func() string {
		_, header := send(t, http.MethodOptions, "/v1/rule-parts?lang=en", page, map[string]string{
			"Access-Control-Request-Method": http.MethodGet, "Access-Control-Request-Headers": "authorization,if-none-match",
		})
		if header.Get(allowed) != page || !strings.Contains(strings.ToLower(header.Get("Access-Control-Allow-Headers")), "if-none-match") {
			return "the web app's page may not send If-None-Match"
		}
		return ""
	})
	soon(t, func() string {
		_, header := send(t, http.MethodGet, "/v1/rule-parts?lang=en", page, nil) // a refusal says it too
		if !strings.Contains(strings.ToLower(header.Get("Access-Control-Expose-Headers")), "etag") {
			return "the web app's page may not read an ETag"
		}
		return ""
	})
}

func TestCoreListRulePartsNeedsOurLogin(t *testing.T) {
	needsOurLogin(t, func(client smoke.CoreClient) *deploytest.Reply {
		return client.ListRuleParts(smoke.CoreListRulePartsRequest{Query: url.Values{"lang": {"en"}}})
	})
}
