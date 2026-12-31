// These are the tests of renameLabel, a call of the API core. The pipeline runs them against each environment after it
// has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
package smoke_test

import (
	"strings"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

func renaming(account, id, name string) smoke.CoreRenameLabelRequest {
	return smoke.CoreRenameLabelRequest{Acct: account, Label: id, Body: map[string]any{"name": name}}
}

func renameLabel(t *testing.T, account, id, name string) *deploytest.Reply {
	t.Helper()
	reply := loggedIn(t).RenameLabel(renaming(account, id, name))
	reply.Answered()
	fits(t, "renameLabel", reply)
	return reply
}

func TestCoreRenameLabel(t *testing.T) {
	one, two, free := twoLabels(t)
	for _, name := range []string{free, free, one.Name} { // a repeat changes nothing, and then it gets its old name back
		if got := labelIn(t, "rename a label", renameLabel(t, madeup.Account, one.ID, name)); got.ID != one.ID || got.Name != name {
			t.Error("the reply has another label, or another name")
		}
		isListed(t, "renamed", one.ID, name)
	}
	isTaken(t, "the other's name", renameLabel(t, madeup.Account, one.ID, strings.ToLower(two.Name)))
	isNotFound(t, "no such label", renameLabel(t, madeup.Account, noLabel, free))
	isNotFound(t, "another account", renameLabel(t, madeup.OtherAccount, one.ID, free))
}

func TestCoreRenameLabelNeedsOurLogin(t *testing.T) {
	needsOurLogin(t, func(client smoke.CoreClient) *deploytest.Reply {
		return client.RenameLabel(renaming(madeup.Account, noLabel, labelNames[0]))
	})
}
