// These are the tests of listLabels, a call of the API core. The pipeline runs them against each environment after it
// has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// An account can have 200 labels, and the deleted ones count and can't be found again. So the tests of labels never leave
// one deleted, and use the same two in every run. Only the first run after a reset makes any, or one after a run that was
// stopped between deleting a label and restoring it.
package smoke_test

import (
	"crypto/rand"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

type label struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Total   int    `json:"total"`
	Unseen  int    `json:"unseen"`
	Deleted string `json:"deleted"`
}

var noLabel = "lb_" + noThread

// labelNames are one more than the labels that the tests use, so that one of them is always free to rename a label to.
var labelNames = []string{"Made-up label 1", "Made-up label 2", "Made-up label 3"}

func labels(t *testing.T) []label {
	t.Helper()
	reply := loggedIn(t).ListLabels(smoke.CoreListLabelsRequest{Acct: madeup.Account})
	reply.Answered()
	fits(t, "listLabels", reply)
	if reply.Status != http.StatusOK {
		t.Fatalf("the status of listLabels is %d, not 200", reply.Status)
	}
	var got struct{ Labels []label }
	reply.JSON(&got)
	return got.Labels
}

// twoLabels gives two labels of the made-up account, and the name that neither has. It makes them if they aren't there.
func twoLabels(t *testing.T) (one, two label, free string) {
	t.Helper()
	beMember(t)
	ours := slices.DeleteFunc(labels(t), func(l label) bool { return !slices.Contains(labelNames, l.Name) })
	unused := slices.DeleteFunc(slices.Clone(labelNames), func(name string) bool {
		return slices.ContainsFunc(ours, func(l label) bool { return l.Name == name })
	})
	for len(ours) < 2 {
		ours, unused = append(ours, makeLabel(t, unused[0])), unused[1:]
	}
	if len(unused) == 0 { // two runs at once could do this
		is(t, "delete a third label", deleteLabel(t, madeup.Account, ours[2].ID), http.StatusNoContent)
		unused = []string{ours[2].Name}
	}
	return ours[0], ours[1], unused[0]
}

// makeLabel makes a label with the same request twice at once, which makes one.
func makeLabel(t *testing.T, name string) label {
	t.Helper()
	key, client, replies := rand.Text(), loggedIn(t), make([]*deploytest.Reply, 2)
	var group sync.WaitGroup
	for i := range replies {
		group.Go(func() { replies[i] = client.CreateLabel(creating(madeup.Account, key, name)) })
	}
	group.Wait()
	made := make([]label, len(replies))
	for i, reply := range replies {
		reply.Answered()
		fits(t, "createLabel", reply)
		made[i] = labelIn(t, "make a label", reply)
	}
	if made[0] != made[1] || made[0].Name != name {
		t.Fatal("two repeats at once made two labels, or one with another name")
	}
	return made[0]
}

func labelIn(t *testing.T, what string, reply *deploytest.Reply) label {
	t.Helper()
	if reply.Status != http.StatusOK {
		t.Fatalf("%s: the status is %d, not 200", what, reply.Status)
	}
	var got label
	reply.JSON(&got)
	return got
}

func is(t *testing.T, what string, reply *deploytest.Reply, status int) {
	t.Helper()
	if reply.Status != status {
		t.Fatalf("%s: the status is %d, not %d", what, reply.Status, status)
	}
}

// isTaken fails the test unless the reply says that another label has the name.
func isTaken(t *testing.T, what string, reply *deploytest.Reply) {
	t.Helper()
	if reply.Status != http.StatusConflict || !strings.Contains(string(reply.Body), `{"in":"body","name":"/name"}`) {
		t.Errorf("%s: the status is %d, not 409, or it doesn't say that the name is the trouble", what, reply.Status)
	}
}

// isListed fails the test unless listLabels has the label with this name, or with none doesn't have it. Startup has to give
// the same labels, in the same order.
func isListed(t *testing.T, when, id, name string) {
	t.Helper()
	listed, started := labels(t), startup(t).Accounts[0].Labels
	same := func(a, b label) bool { return a.ID == b.ID && a.Name == b.Name }
	if !slices.EqualFunc(listed, started, same) {
		t.Errorf("%s: startup doesn't give the labels that listLabels does", when)
	}
	i := slices.IndexFunc(listed, func(l label) bool { return l.ID == id })
	switch {
	case i < 0 && name != "":
		t.Errorf("%s: the label isn't listed", when)
	case i >= 0 && listed[i].Name != name:
		t.Errorf("%s: the label is listed, and shouldn't be, or not with that name", when)
	}
}

func TestCoreListLabels(t *testing.T) {
	one, two, _ := twoLabels(t)
	isListed(t, "one label", one.ID, one.Name)
	isListed(t, "the other", two.ID, two.Name)
	reply := loggedIn(t).ListLabels(smoke.CoreListLabelsRequest{Acct: madeup.OtherAccount})
	reply.Answered()
	fits(t, "listLabels", reply)
	isNotFound(t, "another account", reply)
}

func TestCoreListLabelsNeedsOurLogin(t *testing.T) {
	needsOurLogin(t, func(client smoke.CoreClient) *deploytest.Reply {
		return client.ListLabels(smoke.CoreListLabelsRequest{Acct: madeup.Account})
	})
}
