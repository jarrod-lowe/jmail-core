package intake

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/awstest"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/byaddress"
)

func madeUpAddress(name string) contract.Address {
	return contract.Address{Kind: "madeup", Value: name + "@madeup.example"}
}

// toOrFrom gives the messages of an address, as far as they fit on a page.
func (w *world) toOrFrom(name string, onlyFrom bool) (ids []string) {
	w.Helper()
	page, err := byaddress.Read(w.Context(), w.intake.dynamo, "main", "a1", madeUpAddress(name), onlyFrom, "")
	w.must(err)
	for _, m := range page.Messages {
		ids = append(ids, m.ID)
	}
	return ids
}

// answering has DynamoDB give this answer instead of its own, where it isn't nil.
func (w *world) answering(instead func(dynamotest.Request) dynamotest.Answer) {
	w.Helper()
	server := dynamotest.New(w.T, func(r dynamotest.Request) (int, string) {
		if answer := instead(r); answer != nil {
			return answer(r)
		}
		return w.table.Answer(r)
	})
	w.intake = intake(awstest.New(w.T, server, byUse(w.T, w.bucket)).Config())
}

func TestEverythingOfAnAddress(t *testing.T) {
	w := newWorld(t)
	m := newMessage(t)
	w.upload(m)
	got := w.commit(m)
	for _, c := range []struct {
		name     string
		onlyFrom bool
		want     []string
	}{
		{"someone", false, []string{got.MessageID}}, {"someone", true, []string{got.MessageID}},
		{"me", false, []string{got.MessageID}}, {"me", true, nil}, {"other", false, nil},
	} {
		if ids := w.toOrFrom(c.name, c.onlyFrom); !slices.Equal(ids, c.want) {
			t.Errorf("%s has %v, not %v", c.name, ids, c.want)
		}
	}
}

func TestAMessageTo1000(t *testing.T) {
	w := newWorld(t)
	m := newMessage(t)
	from := m.envelope.Participants[1]
	m.envelope.Participants = []contract.Participant{from}
	for n := range 999 {
		m.envelope.Participants = append(m.envelope.Participants, contract.Participant{
			Role: contract.RoleTo, Address: madeUpAddress(fmt.Sprintf("to%03d", n)),
		})
	}
	w.upload(m)
	got := w.commit(m)
	w.checkOne(got)
	if n := len(w.rows("AD#")); n != 1000 {
		t.Errorf("there are %d rows of addresses", n)
	}
	for _, name := range []string{"someone", "to000", "to998"} {
		if ids := w.toOrFrom(name, false); !slices.Equal(ids, []string{got.MessageID}) {
			t.Errorf("%s has %v", name, ids)
		}
	}
}

// Another delivery adds who it was delivered to. What the message says is as it was first stored.
func TestOnlyTheFirstDeliveryHasAddresses(t *testing.T) {
	w := newWorld(t)
	m := newMessage(t)
	w.upload(m)
	w.commit(m)
	w.commit(m)
	m.envelope.DeliveryID = "d2"
	m.envelope.Participants = append(m.envelope.Participants, contract.Participant{Role: contract.RoleCc, Address: madeUpAddress("late")})
	w.commit(m)
	if n := len(w.rows("AD#")); n != 2 {
		t.Errorf("there are %d rows of addresses, not 2", n)
	}
}

// Whoever removes the rows finds them by the addresses in the stored envelope, so a row with none would be there for ever.
func TestTheEnvelopeComesBeforeTheAddresses(t *testing.T) {
	w := newWorld(t)
	m := newMessage(t)
	w.upload(m)
	writes := 0
	w.answering(func(r dynamotest.Request) dynamotest.Answer {
		switch r.Operation {
		case "BatchWriteItem":
			writes++
			if len(w.rows("M#")) != 0 {
				t.Error("the message is stored before its addresses")
			}
			for name := range w.bucket.Files() {
				if strings.Contains(name, "/"+envelopeFile) {
					return nil
				}
			}
			t.Error("the addresses are written before the envelope")
		case "TransactWriteItems":
			if writes == 0 {
				t.Error("the message is stored before its addresses")
			}
		}
		return nil
	})
	w.commit(m)
}

func TestNoMessageWithoutItsAddresses(t *testing.T) {
	w := newWorld(t)
	m := newMessage(t)
	w.upload(m)
	var refusing atomic.Bool
	refusing.Store(true)
	w.answering(func(r dynamotest.Request) dynamotest.Answer {
		if r.Operation == "BatchWriteItem" && refusing.Load() {
			return func(dynamotest.Request) (int, string) { return dynamotest.Denied() }
		}
		return nil
	})
	_, err := w.intake.Commit(t.Context(), w.heard, madeUpType, m.envelope)
	if err == nil || strings.Contains(err.Error(), "madeup.example") {
		t.Errorf("the error is %v", err)
	}
	if len(w.rows("M#")) != 0 {
		t.Error("the message is stored")
	}
	refusing.Store(false)
	got := w.commit(m)
	if ids := w.toOrFrom("someone", false); !slices.Equal(ids, []string{got.MessageID}) {
		t.Errorf("after another try, the sender has %v", ids)
	}
}

// The rows are there then, and lead to nothing until the type tries again.
func TestTheAddressesOfAMessageThatIsNotStored(t *testing.T) {
	w := newWorld(t)
	m := newMessage(t)
	w.upload(m)
	var refusing atomic.Bool
	refusing.Store(true)
	w.answering(func(r dynamotest.Request) dynamotest.Answer {
		if r.Operation == "TransactWriteItems" && refusing.Load() {
			return func(dynamotest.Request) (int, string) { return http.StatusInternalServerError, `{}` }
		}
		return nil
	})
	if _, err := w.intake.Commit(t.Context(), w.heard, madeUpType, m.envelope); err == nil || errors.Is(err, ErrPrepareAgain) {
		t.Fatalf("the error is %v", err)
	}
	if n, ids := len(w.rows("AD#")), w.toOrFrom("someone", false); n != 2 || len(ids) != 0 {
		t.Errorf("there are %d rows of addresses, and the sender has %v", n, ids)
	}
	refusing.Store(false)
	got := w.commit(m)
	if n, ids := len(w.rows("AD#")), w.toOrFrom("someone", false); n != 2 || !slices.Equal(ids, []string{got.MessageID}) {
		t.Errorf("after another try there are %d rows of addresses, and the sender has %v", n, ids)
	}
}
