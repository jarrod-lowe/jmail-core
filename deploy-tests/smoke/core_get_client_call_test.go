// These are the tests of getClient, a call of the API core, and of which web pages may use the API. The pipeline runs
// them against each environment after it has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// The call takes 1 request a second, and 10 at one moment. So make few here: a run has 7, or a few more just after a change.
package smoke_test

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

const otherSite = "https://elsewhere.example"

// webApp is the address of the web app, as cors_origins in rdk/core.yaml and return_to in rdk/people.yaml have it.
func webApp(t *testing.T) string {
	t.Helper()
	if deploytest.EnvironmentType(t) != deploytest.Dev {
		t.Skip("this environment has no web app yet: give its address here when it has")
	}
	return "https://d2y5ee6ylf3meu.cloudfront.net"
}

type connection struct {
	Client string `json:"client"`
	API    string `json:"api"`
	Login  struct {
		Issuer   string   `json:"issuer"`
		Pages    string   `json:"pages"`
		ClientID string   `json:"clientId"`
		Scopes   []string `json:"scopes"`
	} `json:"login"`
	Live place `json:"live"`
}

// apiAddress is where the tests find the API. smoke.Core uses the same variable, and skips a test when it isn't set.
func apiAddress(t *testing.T) string {
	t.Helper()
	smoke.Core(t)
	return strings.TrimSuffix(os.Getenv("RDK_API_CORE_URL"), "/")
}

func connect(t *testing.T, client string) connection {
	t.Helper()
	reply := smoke.Core(t).Unsigned().GetClient(smoke.CoreGetClientRequest{Name: client})
	reply.Answered()
	fits(t, "getClient", reply)
	if reply.Status != http.StatusOK {
		t.Fatalf("the status for %s is %d, not 200", client, reply.Status)
	}
	var got connection
	reply.JSON(&got)
	if got.Client != client {
		t.Errorf("the answer for %s is for another client", client)
	}
	if got.API != apiAddress(t) {
		t.Errorf("the answer for %s doesn't have the address that it was asked at", client)
	}
	return got
}

func TestCoreGetClientGivesEachClientItsOwn(t *testing.T) {
	web, cli := connect(t, "web"), connect(t, "cli")
	if web.Login.ClientID == cli.Login.ClientID {
		t.Error("web and cli have the same client ID")
	}
	if web.Login.Issuer != cli.Login.Issuer || web.Login.Pages != cli.Login.Pages {
		t.Error("web and cli don't log in at the same place")
	}
	if slices.Sort(web.Login.Scopes); !slices.Equal(web.Login.Scopes, []string{"jmail-core/api", "openid"}) {
		t.Errorf("web can ask for %v, and not for only a login and jmail-core/api", web.Login.Scopes)
	}
	if !slices.Contains(cli.Login.Scopes, "jmail-core/api") {
		t.Error("cli can't ask for jmail-core/api")
	}
	if web.Live != cli.Live {
		t.Error("web and cli don't listen at the same place")
	}
	t.Run("the login page opens for web", func(t *testing.T) { loginPageOpens(t, web) })
}

func TestCoreGetClientOfAnUnknownName(t *testing.T) {
	reply := smoke.Core(t).Unsigned().GetClient(smoke.CoreGetClientRequest{Name: "nobody"})
	reply.Answered()
	fits(t, "getClient", reply)
	if reply.Status != http.StatusNotFound {
		t.Errorf("the status is %d, not 404", reply.Status)
	}
}

// The answer's api is made from the Host of the request. AWS answers only for the API's own names, so nobody can have
// core name another host.
func TestCoreGetClientNamesNoOtherHost(t *testing.T) {
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, apiAddress(t)+"/v1/clients/web", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Host = "elsewhere.example"
	reply, err := (&http.Client{Timeout: 35 * time.Second}).Do(request)
	if err != nil {
		return // refused, which is right too
	}
	defer func() { _ = reply.Body.Close() }()
	body, err := io.ReadAll(reply.Body)
	if err != nil {
		t.Fatal("the answer can't be read")
	}
	if reply.StatusCode == http.StatusOK || strings.Contains(string(body), request.Host) {
		t.Errorf("a request for another host is answered: the status is %d", reply.StatusCode)
	}
}

// loginPageOpens asks for a login as the web app does, and stops at Cognito's page. Nobody logs in.
func loginPageOpens(t *testing.T, web connection) {
	t.Helper()
	pages, err := url.Parse(web.Login.Pages)
	if err != nil {
		t.Fatal("the address of the login pages can't be read")
	}
	question := url.Values{
		"client_id": {web.Login.ClientID}, "response_type": {"code"}, "scope": {strings.Join(web.Login.Scopes, " ")},
		"redirect_uri": {webApp(t) + "/callback"}, "state": {"madeup"},
		// The challenge of a verifier that nobody has, so a code would be of no use.
		"code_challenge": {strings.Repeat("a", 43)}, "code_challenge_method": {"S256"},
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	browser := &http.Client{Timeout: 30 * time.Second, Jar: jar}
	reply, err := browser.Get(web.Login.Pages + "/oauth2/authorize?" + question.Encode())
	if err != nil {
		t.Fatal("the login page doesn't answer")
	}
	defer func() { _ = reply.Body.Close() }()
	// Cognito sends the browser to a page of its own for a mistake, or back to the app with an error.
	at := reply.Request.URL
	if reply.StatusCode != http.StatusOK || at.Host != pages.Host || at.Path != "/login" || at.Query().Has("error") {
		t.Errorf("Cognito doesn't show its login page: the status is %d, on the page %s%s", reply.StatusCode, at.Host, at.Path)
	}
}

// send makes a request as a browser does for a page of a site, and gives what the reply lets that page do.
func send(t *testing.T, method, path, site string, headers map[string]string) (status int, header http.Header) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), method, apiAddress(t)+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Origin", site)
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	reply, err := (&http.Client{Timeout: 35 * time.Second}).Do(request)
	if err != nil {
		t.Fatalf("no answer to %s %s", method, path)
	}
	defer func() { _ = reply.Body.Close() }()
	_, _ = io.Copy(io.Discard, reply.Body)
	return reply.StatusCode, reply.Header
}

// soon tries again for a little while: just after a change of the list of pages, AWS's old and new answers can alternate.
func soon(t *testing.T, wrong func() string) {
	t.Helper()
	problem := wrong()
	for try := 1; problem != "" && try < 4; try++ {
		time.Sleep(5 * time.Second)
		problem = wrong()
	}
	if problem != "" {
		t.Error(problem)
	}
}

const allowed = "Access-Control-Allow-Origin"

// This is what a browser asks before the page's own request. It is for a call that needs a login and a header of its own.
func TestCoreLetsOnlyTheWebAppsPageCall(t *testing.T) {
	ask := func(site string) http.Header {
		_, header := send(t, http.MethodOptions, "/v1/accounts/madeup1/threads:modify", site, map[string]string{
			"Access-Control-Request-Method": http.MethodPost, "Access-Control-Request-Headers": "authorization,content-type,idempotency-key",
		})
		return header
	}
	page := webApp(t)
	soon(t, func() string {
		header := ask(page)
		if header.Get(allowed) != page || !strings.Contains(header.Get("Access-Control-Allow-Methods"), http.MethodPost) {
			return "the web app's page may not call the API"
		}
		headers := strings.Split(strings.ToLower(strings.ReplaceAll(header.Get("Access-Control-Allow-Headers"), " ", "")), ",")
		for _, name := range []string{"authorization", "content-type", "idempotency-key"} {
			if !slices.Contains(headers, name) {
				return "the web app's page may not send the header " + name
			}
		}
		if header.Get("Access-Control-Allow-Credentials") != "" {
			return "the web app's page may send cookies"
		}
		return ""
	})
	soon(t, func() string {
		if ask(otherSite).Get(allowed) != "" {
			return "a page of another site may call the API"
		}
		return ""
	})
}

func TestCoreLetsOnlyTheWebAppsPageReadAnAnswer(t *testing.T) {
	page := webApp(t)
	for site, want := range map[string]string{page: page, otherSite: ""} {
		soon(t, func() string {
			status, header := send(t, http.MethodGet, "/v1/clients/web", site, nil)
			if status != http.StatusOK {
				return "a request with an Origin isn't answered"
			}
			if header.Get(allowed) != want {
				return "the wrong sites can read an answer: tried from " + site
			}
			return ""
		})
	}
}
