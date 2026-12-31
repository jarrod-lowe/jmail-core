// These are the tests of createLabel, a call of the API core. The pipeline runs them against each environment after it
// has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// twoLabels makes a label, if there is none to use. So nothing here makes one more in each run.
package smoke_test

import (
	"crypto/rand"
	"net/http"
	"strings"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

func creating(account, key, name string) smoke.CoreCreateLabelRequest {
	request := smoke.CoreCreateLabelRequest{Acct: account, Header: http.Header{}, Body: map[string]any{"name": name}}
	if key != "" {
		request.Header.Set("Idempotency-Key", key)
	}
	return request
}

func createLabel(t *testing.T, account, key, name string) *deploytest.Reply {
	t.Helper()
	reply := loggedIn(t).CreateLabel(creating(account, key, name))
	reply.Answered()
	fits(t, "createLabel", reply)
	return reply
}

func TestCoreCreateLabelRefusesANameThatIsTaken(t *testing.T) {
	one, _, _ := twoLabels(t)
	isTaken(t, "the same name in capitals", createLabel(t, madeup.Account, rand.Text(), "  "+strings.ToUpper(one.Name)))
}

func TestCoreCreateLabelRefusesWhatIsWrong(t *testing.T) {
	beMember(t)
	is(t, "no key", createLabel(t, madeup.Account, "", labelNames[0]), http.StatusBadRequest)
	is(t, "only space", createLabel(t, madeup.Account, rand.Text(), " "), http.StatusBadRequest)
	is(t, "too long", createLabel(t, madeup.Account, rand.Text(), strings.Repeat("a", 61)), http.StatusBadRequest)
	isNotFound(t, "another account", createLabel(t, madeup.OtherAccount, rand.Text(), labelNames[0]))
}

func TestCoreCreateLabelNeedsOurLogin(t *testing.T) {
	needsOurLogin(t, func(client smoke.CoreClient) *deploytest.Reply {
		return client.CreateLabel(creating(madeup.Account, rand.Text(), labelNames[0]))
	})
}
