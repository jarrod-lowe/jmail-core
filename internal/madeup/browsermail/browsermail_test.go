package browsermail_test

import (
	"net/http"
	"testing"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/internal/madeup/browsermail"
	"github.com/jarrod-lowe/jmail-core/internal/madeup/madeuptype"
	"github.com/jarrod-lowe/jmail-core/typekit"
	"github.com/jarrod-lowe/jmail-core/typekit/fakecore"
)

func start(t *testing.T) (*fakecore.Core, *typekit.Client) {
	t.Helper()
	core := fakecore.New(t)
	client, err := typekit.New(core.URL, madeuptype.Sample, core.Config())
	if err != nil {
		t.Fatal(err)
	}
	return core, client
}

func claim(core *fakecore.Core, account string) {
	core.Claim(account, contract.Address{Kind: madeup.AddressKind, Value: madeup.BrowserAddress})
}

func TestStoreIsOnceForAll(t *testing.T) {
	core, client := start(t)
	claim(core, madeup.BrowserAccount)
	first, ok, err := browsermail.Store(t.Context(), client)
	if err != nil || !ok {
		t.Fatalf("it is %t, with the error %v", ok, err)
	}
	if again, ok, err := browsermail.Store(t.Context(), client); err != nil || !ok || again != first {
		t.Errorf("a repeat gave %t, another message, or the error %v", ok, err)
	}
	messages := core.Messages()
	if len(messages) != 1 {
		t.Fatalf("there are %d messages", len(messages))
	}
	if m := messages[0]; m.Account != madeup.BrowserAccount || m.Envelope.Title != madeup.BrowserSubject ||
		m.Envelope.SenderVerified != contract.VerifiedYes {
		t.Errorf("the message is %+v", m)
	}
}

func TestStoreWithoutTheAccount(t *testing.T) {
	core, client := start(t)
	for _, owner := range []string{"", "another"} {
		if owner != "" {
			claim(core, owner)
		}
		if _, ok, err := browsermail.Store(t.Context(), client); err != nil || ok {
			t.Errorf("it is %t, with the error %v", ok, err)
		}
	}
	if _, registered := core.Manifest(madeuptype.Sample); registered || len(core.Messages()) != 0 {
		t.Error("it wrote something")
	}
}

func TestStoreFails(t *testing.T) {
	for _, call := range []typekit.Call{typekit.CallResolve, typekit.CallRegister, typekit.CallCommit} {
		core, client := start(t)
		claim(core, madeup.BrowserAccount)
		core.Fail(call, http.StatusForbidden)
		if _, ok, err := browsermail.Store(t.Context(), client); err == nil || ok {
			t.Errorf("%s: it is %t, with no error", call, ok)
		}
	}
}
