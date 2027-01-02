// These are the tests of putManifest, a call of the API core. The pipeline runs them against each environment after it
// has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// A type stays registered, as nothing can take that back yet. So there are made-up types in test, and none in prod.
package smoke_test

import (
	"net/http"
	"testing"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/internal/madeup/madeuptype"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

const (
	madeUpType = "madeup" // whose messages the other tests store
	// strictType is only for the tests of refusals, so that a mistake there can't spoil the others.
	strictType = "madeupStrict"
	// unknownType must never be registered.
	unknownType = "madeupUnknown"
)

// beType registers the made-up type of the other tests, and does what beMember does.
func beType(t *testing.T) {
	t.Helper()
	beMember(t)
	register(t, madeUpType, madeuptype.Manifest(madeUpType))
}

// putManifest gives core's answer to a manifest, which is a contract.Manifest or anything else.
func putManifest(t *testing.T, name string, manifest any) *deploytest.Reply {
	t.Helper()
	reply := smoke.Core(t).PutManifest(smoke.CorePutManifestRequest{Type: name, Body: manifest})
	reply.Answered()
	fits(t, "putManifest", reply)
	return reply
}

func register(t *testing.T, name string, manifest contract.Manifest) {
	t.Helper()
	if reply := putManifest(t, name, manifest); reply.Status != http.StatusNoContent {
		t.Fatalf("the status of putManifest is %d, not 204", reply.Status)
	}
}

// wrongAt fails the test unless core refused with this status and kind, and named exactly this place.
func wrongAt(t *testing.T, reply *deploytest.Reply, status int, kind, in, name string) {
	t.Helper()
	if reply.Status != status {
		t.Errorf("the status is %d, not %d", reply.Status, status)
		return
	}
	var got struct {
		Error struct {
			Kind   string
			Fields []struct{ In, Name string }
		}
	}
	reply.JSON(&got)
	if got.Error.Kind != kind || len(got.Error.Fields) != 1 || got.Error.Fields[0].In != in || got.Error.Fields[0].Name != name {
		t.Errorf("the error isn't %s with only the place %q of the %s", kind, name, in)
	}
}

func TestCorePutManifestTwice(t *testing.T) {
	beType(t)
	beType(t)
}

// After each refusal the type is still registered with its good manifest: core takes that one again, which it wouldn't
// if the audience had changed, and still knows the type.
func TestCorePutManifestKeepsTheLastGoodOne(t *testing.T) {
	beMember(t)
	good := madeuptype.Manifest(strictType)
	register(t, strictType, good)

	noWords, changed, private := good, good, madeuptype.Manifest(madeuptype.Sample)
	noWords.Words = map[string]map[string]string{"en": {contract.PhraseName: "Made up"}}
	changed.Audience = contract.AudienceAccount
	private.Type, private.Audience = strictType, contract.AudienceAccount
	for name, tc := range map[string]struct {
		manifest    any
		status      int
		kind, place string
	}{
		"half of the words":  {noWords, http.StatusBadRequest, "invalidRequest", "/words/en"},
		"private, and sends": {private, http.StatusBadRequest, "invalidRequest", "/compose/finish"},
		"another's manifest": {madeuptype.Manifest(madeUpType), http.StatusBadRequest, "invalidRequest", "/type"},
		"a changed audience": {changed, http.StatusConflict, "conflict", "/audience"},
	} {
		t.Run(name, func(t *testing.T) {
			wrongAt(t, putManifest(t, strictType, tc.manifest), tc.status, tc.kind, "body", tc.place)
			request := prepareRequest(madeup.Account, "made-up-manifest")
			request.Type = strictType
			reply := smoke.Core(t).PrepareMessage(request)
			reply.Answered()
			fits(t, "prepareMessage", reply)
			if reply.Status != http.StatusOK {
				t.Errorf("the status of prepareMessage is %d, not 200", reply.Status)
			}
			register(t, strictType, good)
		})
	}
}

// These change nothing, so prod has them too.
func TestCoreTakesNoMessageOfAnUnknownType(t *testing.T) {
	prepare := prepareRequest("madeup0", "made-up")
	prepare.Type = unknownType
	reply := smoke.Core(t).PrepareMessage(prepare)
	reply.Answered()
	fits(t, "prepareMessage", reply)
	wrongAt(t, reply, http.StatusConflict, "conflict", "path", "type")

	commit := newMessage(t).request("madeup0", "d1")
	commit.Type = unknownType
	reply = smoke.Core(t).CommitMessage(commit)
	reply.Answered()
	fits(t, "commitMessage", reply)
	wrongAt(t, reply, http.StatusConflict, "conflict", "path", "type")
}

// AWS refuses a request that is not signed, and the function never gets it.
func TestCorePutManifestRefusesUnsigned(t *testing.T) {
	smoke.Core(t).Unsigned().PutManifest(smoke.CorePutManifestRequest{
		Type: strictType, Body: madeuptype.Manifest(strictType),
	}).Refused()
}
