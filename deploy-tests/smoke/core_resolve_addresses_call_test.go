// These are the tests of resolveAddresses, a call of the API core. The pipeline runs them against each environment
// after it has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
package smoke_test

import (
	"net/http"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
)

func resolve(values ...string) smoke.CoreResolveAddressesRequest {
	type address struct {
		Kind  string `json:"kind"`
		Value string `json:"value"`
	}
	var body struct {
		Addresses []address `json:"addresses"`
	}
	for _, value := range values {
		body.Addresses = append(body.Addresses, address{madeup.AddressKind, value})
	}
	return smoke.CoreResolveAddressesRequest{Type: "madeup", Body: body}
}

// The first of the addresses that anybody owns decides, whatever comes after it.
func TestCoreResolveAddressesGivesTheFirstOwner(t *testing.T) {
	beMember(t) // which makes sure that the addresses have their owners
	const nobodys = "nobody@madeup.example"
	for name, tc := range map[string]struct {
		candidates []string
		want       string
	}{
		"the exact address first": {[]string{madeup.Address, madeup.OtherAddress}, `{"account":"` + madeup.Account + `"}`},
		"the pattern first":       {[]string{madeup.OtherAddress, madeup.Address}, `{"account":"` + madeup.OtherAccount + `"}`},
		"after one of nobody's":   {[]string{nobodys, madeup.OtherAddress}, `{"account":"` + madeup.OtherAccount + `"}`},
		"only one of nobody's":    {[]string{nobodys}, `{}`},
	} {
		t.Run(name, func(t *testing.T) {
			reply := smoke.Core(t).ResolveAddresses(resolve(tc.candidates...))
			reply.Answered()
			fits(t, "resolveAddresses", reply)
			if reply.Status != http.StatusOK {
				t.Fatalf("the status is %d, not 200", reply.Status)
			}
			if string(reply.Body) != tc.want {
				t.Error("the body is not exactly the account that was expected")
			}
		})
	}
}

// AWS refuses a request that is not signed, and the function never gets it.
func TestCoreResolveAddressesRefusesUnsigned(t *testing.T) {
	smoke.Core(t).Unsigned().ResolveAddresses(resolve(madeup.Address)).Refused()
}
