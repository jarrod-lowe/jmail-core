// These are the tests of restoreLabel, a call of the API core. The pipeline runs them against each environment after it
// has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
package smoke_test

import (
	"net/http"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

// restoring asks for a label back. With no name, it gets its own.
func restoring(account, id, name string) smoke.CoreRestoreLabelRequest {
	body := map[string]any{"id": id}
	if name != "" {
		body["name"] = name
	}
	return smoke.CoreRestoreLabelRequest{Acct: account, Body: body}
}

func restoreLabel(t *testing.T, account, id, name string) *deploytest.Reply {
	t.Helper()
	reply := loggedIn(t).RestoreLabel(restoring(account, id, name))
	reply.Answered()
	fits(t, "restoreLabel", reply)
	return reply
}

// A label is deleted, another takes its name, and it comes back with the name that was free. So the two labels end with
// other names than they had, which the next run can use as well.
func TestCoreRestoreLabel(t *testing.T) {
	one, two, free := twoLabels(t)
	// Or it would be lost, if the test ends early. One that is there already stays as it is. It isn't a Cleanup, as no request
	// can be made in one.
	defer func() {
		if reply := loggedIn(t).RestoreLabel(restoring(madeup.Account, one.ID, free)); reply.Status != http.StatusOK {
			loggedIn(t).RestoreLabel(restoring(madeup.Account, one.ID, ""))
		}
	}()
	for range 2 {
		is(t, "delete a label", deleteLabel(t, madeup.Account, one.ID), http.StatusNoContent)
		isListed(t, "deleted", one.ID, "")
	}
	isNotFound(t, "rename a deleted label", renameLabel(t, madeup.Account, one.ID, free))
	for range 2 {
		if got := labelIn(t, "restore a label", restoreLabel(t, madeup.Account, one.ID, "")); got.ID != one.ID || got.Name != one.Name {
			t.Error("the label didn't come back as it was")
		}
		isListed(t, "restored", one.ID, one.Name)
	}

	is(t, "delete it again", deleteLabel(t, madeup.Account, one.ID), http.StatusNoContent)
	labelIn(t, "give its name to another", renameLabel(t, madeup.Account, two.ID, one.Name))
	isTaken(t, "restore it when its name has gone", restoreLabel(t, madeup.Account, one.ID, ""))
	if got := labelIn(t, "restore it with another name", restoreLabel(t, madeup.Account, one.ID, free)); got.ID != one.ID || got.Name != free {
		t.Error("the label didn't come back with the other name")
	}
	isListed(t, "restored with another name", one.ID, free)
	isListed(t, "the other, with its name", two.ID, one.Name)
}

func TestCoreRestoreLabelThatIsNotTheCallers(t *testing.T) {
	beMember(t)
	isNotFound(t, "no such label", restoreLabel(t, madeup.Account, noLabel, ""))
	isNotFound(t, "another account", restoreLabel(t, madeup.OtherAccount, noLabel, ""))
}

func TestCoreRestoreLabelNeedsOurLogin(t *testing.T) {
	needsOurLogin(t, func(client smoke.CoreClient) *deploytest.Reply {
		return client.RestoreLabel(restoring(madeup.Account, noLabel, ""))
	})
}
