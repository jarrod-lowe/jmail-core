// These are the tests of the live updates, over a real connection. The pipeline runs them against each environment after it
// has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// A login for tests gives no ID token, so nothing here tries one: rdk's own code refuses it, as it has no scope.
//
// Each run leaves a few small messages in a made-up account, as nothing may delete them yet.
package smoke_test

import (
	"crypto/rand"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
)

// liveAt is what getClient gives. It is asked once in a run, as few calls of it are allowed.
var liveAt place

// listening connects as the test login tester, who listens to the account that is theirs. It also gives the channel, as
// startup names it.
func listening(t *testing.T) (*socket, string) {
	t.Helper()
	beMember(t)
	if liveAt == (place{}) {
		liveAt = connect(t, "web").Live
	}
	channel := startup(t).Accounts[0].LiveChannel
	s := open(t, liveAt, tokenOf(t, smoke.PeopleTester(t)))
	// Just after the first deployment, the leave to ask the check can take a while to count.
	for try := 1; s.listen(channel) != nil; try++ {
		if try == 6 {
			t.Fatal("somebody may not listen to their own account")
		}
		time.Sleep(5 * time.Second)
	}
	return s, channel
}

// hearsSoon changes something until it is heard, as any one message can be lost. The change gives the thread, or
// nothing if it isn't of one.
func hearsSoon(t *testing.T, s *socket, change func(try int) (thread string)) {
	t.Helper()
	for try := range 3 {
		start := time.Now()
		if s.hears(change(try), 5*time.Second) {
			t.Logf("heard %s after the change was asked for", time.Since(start).Round(time.Millisecond))
			return
		}
	}
	t.Error("nothing was heard of three changes")
}

func TestLiveTellsOfAThreadThatChanged(t *testing.T) {
	stored := storeMessage(t)
	arrived := arrivedOf(t, stored.ThreadID)
	s, _ := listening(t)
	hearsSoon(t, s, func(try int) string {
		unread := try%2 != 0
		change := map[string]any{"id": stored.ThreadID, "read": !unread, "arrived": arrived}
		isNow(t, modifyThreads(t, madeup.Account, rand.Text(), change), unread)
		return stored.ThreadID
	})
}

func TestLiveTellsOfLabelsThatChanged(t *testing.T) {
	one, _, free := twoLabels(t)
	s, _ := listening(t)
	names := []string{free, one.Name}
	hearsSoon(t, s, func(try int) string {
		labelIn(t, "rename a label", renameLabel(t, madeup.Account, one.ID, names[try%2]))
		return "" // as there is no thread to name
	})
}

func TestLiveTellsOfANewMessage(t *testing.T) {
	beType(t)
	s, _ := listening(t)
	hearsSoon(t, s, func(int) string {
		m := newMessage(t)
		m.uploadAll(t, "")
		return storedAt(t, smoke.Core(t).CommitMessage(m.request(madeup.Account, "d1"))).ThreadID
	})
}

// That tester may listen to their own account, over the same connection, shows that these are refused for what they are.
func TestLiveRefusesAnotherChannel(t *testing.T) {
	s, own := listening(t)
	changes := strings.TrimSuffix(own, madeup.Account)
	all, _, _ := strings.Cut(strings.TrimPrefix(own, "/"), "/")
	for name, channel := range map[string]string{
		"another account":             changes + madeup.OtherAccount,
		"an account that isn't there": changes + "madeup0",
		"every account":               changes + "*",
		"everything":                  "/" + all + "/*",
		"all below their own":         own + "/*",
		"no account":                  strings.TrimSuffix(changes, "/"),
	} {
		if !errors.Is(s.listen(channel), errRefused) {
			t.Errorf("tester may listen to %s", name)
		}
	}
}

func TestLiveRefusesOtherLogins(t *testing.T) {
	_, channel := listening(t)
	t.Run("a login without the scope", func(t *testing.T) {
		if !errors.Is(open(t, liveAt, tokenOf(t, smoke.PeopleOutsider(t))).listen(channel), errRefused) {
			t.Error("a login without the scope may listen")
		}
	})
	t.Run("a login that is nobody's", func(t *testing.T) {
		if !errors.Is(open(t, liveAt, tokenOf(t, smoke.PeopleStranger(t))).listen(channel), errRefused) {
			t.Error("a login that no user has may listen")
		}
	})
}

// Only core sends.
func TestLiveLetsNoListenerSend(t *testing.T) {
	s, channel := listening(t)
	if !errors.Is(s.publish(channel), errRefused) {
		t.Error("a listener may send")
	}
}
