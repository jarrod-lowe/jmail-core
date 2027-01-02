// This is the proof that core refuses a person's searches past the limit, in AWS. It makes 200 searches, so a deployment
// doesn't run it. To run it, after a change to the limit:
//
//	SEARCH_LIMIT=prove rdk-managed/pipeline/deploy-tests.sh test
//
// They are in quotes, so that they aren't reranked. So all of them cost less than a US cent, and not 40.
package smoke_test

import (
	"net/http"
	"os"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/internal/kernel/quota"
	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"golang.org/x/sync/errgroup"
)

const limitAtOnce = 8 // requests, far below what the whole API takes

func TestCoreSearchLimit(t *testing.T) {
	if os.Getenv("SEARCH_LIMIT") != "prove" {
		t.Skip("it makes 200 searches, so it runs only with SEARCH_LIMIT=prove")
	}
	beMember(t)
	// Else the next tests would be refused. It isn't in t.Cleanup, as the test's context has ended by then, and nothing can be sent.
	defer beMember(t)
	most, again := int(quota.Search.Most), false
	for {
		hour := time.Now().Truncate(time.Hour)
		found, refused := searchPast(t, most+limitAtOnce)
		if !time.Now().Truncate(time.Hour).Equal(hour) && !again {
			t.Log("another clock hour started meanwhile, which has a count of its own, so it is all done again")
			again = true
			beMember(t)
			continue
		}
		if found != most || refused != limitAtOnce {
			t.Errorf("%d searches were answered and %d refused, not %d and %d", found, refused, most, limitAtOnce)
		}
		return
	}
}

// searchPast makes this many searches, and says how many were answered and how many refused. AWS's own refusal, or any other
// answer, fails the test.
func searchPast(t *testing.T, searches int) (found, refused int) {
	t.Helper()
	var answered, past atomic.Int32
	var group errgroup.Group
	group.SetLimit(limitAtOnce)
	for range searches {
		group.Go(func() error {
			reply := loggedIn(t).Search(searching(madeup.Account, `"made up"`))
			reply.Answered()
			fits(t, "search", reply)
			switch reply.Status {
			case http.StatusOK:
				answered.Add(1)
			case http.StatusTooManyRequests:
				past.Add(1)
				var body struct {
					Error struct{ Kind string }
				}
				reply.JSON(&body)
				if body.Error.Kind != "rateLimited" {
					t.Errorf("the kind is %q", body.Error.Kind)
				}
				after := reply.Header.Get("Retry-After")
				if seconds, err := strconv.Atoi(after); err != nil || seconds < 1 || seconds > 3600 {
					t.Errorf("Retry-After is %q", after)
				}
			default:
				t.Errorf("the status is %d", reply.Status)
			}
			return nil
		})
	}
	_ = group.Wait() // what goes wrong fails the test itself
	if t.Failed() {
		t.FailNow()
	}
	return int(answered.Load()), int(past.Load())
}
