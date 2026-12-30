// This is the test of typekit, which is how a message type calls the API core. The pipeline runs it against each
// environment after it has deployed it. To run it yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// Each run leaves a small message in a made-up account, as nothing may delete it yet.
package smoke_test

import (
	"crypto/rand"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/internal/madeup/madeuptype"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/typekit"
)

const sampleType = "sample"

// typekitClient has the credentials that the other tests sign with.
func typekitClient(t *testing.T) *typekit.Client {
	t.Helper()
	address := os.Getenv("RDK_API_CORE_URL") // as smoke.Core has it
	u, err := url.Parse(address)
	if err != nil {
		t.Fatal("the API's address isn't one")
	}
	host := strings.Split(u.Hostname(), ".") // <id>.execute-api.<region>.amazonaws.com
	if len(host) < 5 || host[1] != "execute-api" {
		t.Fatal("the API's address doesn't say which Region it is in")
	}
	cfg, err := config.LoadDefaultConfig(t.Context(), config.WithRegion(host[2]))
	if err != nil {
		t.Fatal("the AWS settings can't be read")
	}
	client, err := typekit.New(address, sampleType, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestCoreTypekitStoresAMessage(t *testing.T) {
	beMember(t) // which skips this if there is nothing to test, and waits for new permissions
	client := typekitClient(t)
	if err := client.Register(t.Context(), madeuptype.Manifest(sampleType)); err != nil {
		t.Fatal(err)
	}
	owner, found, err := client.Resolve(t.Context(), []contract.Address{{Kind: madeup.AddressKind, Value: madeup.Address}})
	if err != nil {
		t.Fatal(err)
	}
	if !found || owner != madeup.Account {
		t.Fatal("the made-up address isn't the made-up account's")
	}
	id := rand.Text()
	m := typekit.Message{
		Envelope: contract.Envelope{
			DedupeKey: "made-up-" + id, DeliveryID: "d1", Direction: contract.DirectionIn, SortAt: time.Now(),
			SenderVerified: contract.VerifiedUnknown, Title: "Made up " + id,
		},
		Content: contract.Content{
			Display: contract.Display{Text: upload}, Text: contract.Text{Body: upload, Full: upload},
		},
		Files: []typekit.File{
			{ID: "raw", Role: contract.FileRaw, MediaType: "text/plain", Charset: "utf-8", Data: []byte(upload)},
			{ID: "empty", Role: contract.FileAttachment, Name: "empty.bin"},
		},
	}
	stored, err := client.Store(t.Context(), madeup.Account, m)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := client.Store(t.Context(), madeup.Account, m); err != nil || again != stored {
		t.Errorf("a repeat gave another answer, or the error %v", err)
	}

	reply := smoke.Core(t).ListThreads(listOf(madeup.Account, "inbox"))
	reply.Answered()
	fits(t, "listThreads", reply)
	if reply.Status != http.StatusOK {
		t.Fatalf("the status is %d, not 200", reply.Status)
	}
	var page threadPage
	reply.JSON(&page)
	if len(page.Threads) == 0 || page.Threads[0].ID != stored.ThreadID || page.Threads[0].Subject != m.Envelope.Title {
		t.Error("the message isn't first in the list")
	}
}
