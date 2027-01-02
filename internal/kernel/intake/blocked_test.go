package intake

import (
	"strconv"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownlabels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

const blockedSenders = "blocked-senders"

// "Trash and spam" in RULES.md: blocking somebody is a label on their contact, and the starting rule does the rest.
func TestBlockedSenders(t *testing.T) {
	w := newWorld(t)
	blocked := ownlabels.Starting[0].ID
	n := 0
	arrives := func(what, address string, sure contract.Verified, isBlocked bool) {
		t.Helper()
		m := from(t, n, address)
		m.envelope.SenderVerified = sure
		n++
		row, got := w.stores(m)
		want := [3]string{"join", "core", "inbox"}
		if isBlocked {
			want = [3]string{blockedSenders, blockedSenders, "spam"}
		}
		if is := [3]string{text(row[threadBy]), text(row[placeBy]), lists.Place(w.rowOf(got.ThreadID))}; is != want {
			t.Errorf("%s: which rules chose its thread and its place, and that place, are %q, and not %q", what, is, want)
		}
	}
	arrives("the first message, which brings the rules and the label", "bad@madeup.example", contract.VerifiedYes, false)
	w.knows("bad@madeup.example", blocked)
	w.knows("@bad.example", blocked)
	w.knows("friend@bad.example")

	arrives("a blocked address", "bad@madeup.example", contract.VerifiedYes, true)
	arrives("somebody who says that they are that", "bad@madeup.example", contract.VerifiedNo, true)
	arrives("somebody else", "good@madeup.example", contract.VerifiedYes, false)
	arrives("a blocked domain", "x@bad.example", contract.VerifiedYes, true)
	arrives("a domain in it", "x@mail.bad.example", contract.VerifiedYes, true)
	arrives("one that only ends like it", "x@notbad.example", contract.VerifiedYes, false)
	arrives("somebody there with a contact of their own", "friend@bad.example", contract.VerifiedYes, false)

	_, err := w.changer().Rename(t.Context(), blocked, "Nuisance")
	w.must(err)
	arrives("the label has another name", "bad@madeup.example", contract.VerifiedYes, true)
	w.must(w.changer().Delete(t.Context(), blocked))
	arrives("the label is deleted", "bad@madeup.example", contract.VerifiedYes, false)
	_, err = w.changer().Restore(t.Context(), blocked, "")
	w.must(err)
	arrives("the label is back", "bad@madeup.example", contract.VerifiedYes, true)
}

// Somebody who is blocked can't take a conversation to spam by answering in it, even one that the account wrote in.
func TestABlockedSenderWhoAnswers(t *testing.T) {
	w := newWorld(t)
	mine := said(t, 0, "me")
	mine.envelope.Direction = contract.DirectionOut
	_, started := w.stores(mine)
	w.stores(said(t, 1, "ana"))
	w.knows("ben@madeup.example", ownlabels.Starting[0].ID)
	row, got := w.stores(said(t, 2, "ben"))
	decided(t, row, blockedSenders, blockedSenders)
	if got.ThreadID == started.ThreadID {
		t.Fatal("it is in the conversation")
	}
	w.isIn(got.ThreadID, "spam", blockedSenders, "")
	w.isIn(started.ThreadID, "inbox", "core", "")
	row, next := w.stores(said(t, 3, "ana"))
	decided(t, row, "join", "")
	if next.ThreadID != started.ThreadID {
		t.Error("the next answer of somebody else isn't in the conversation")
	}
}

// The first copy comes with the most rows when the message moves a thread with the most labels, from another month. "Commits" in
// DATA-MODEL.md counts them.
func TestTheBiggestCommitWithTheFirstCopy(t *testing.T) {
	w := newWorld(t)
	ids := w.makes(9)
	_, got := w.stores(said(t, 0, "ana"))
	thread := w.rowOf(got.ThreadID)
	for _, one := range append(ids, "flagged") {
		thread = lists.PutOn(thread, one, lists.ByYou, 1)
	}
	w.put(lists.Move(thread, "archive", lists.ByYou, 1))
	for _, row := range append(w.rows("RULES"), w.rows("LABELS")...) {
		if sk := text(row[rows.SK]); text(row[rows.PK]) == rows.RulesPartition("a1") || sk == ownlabels.Starting[0].ID {
			_, err := dynamodb.NewFromConfig(w.aws.Config()).TransactWriteItems(t.Context(), &dynamodb.TransactWriteItemsInput{
				TransactItems: []types.TransactWriteItem{{Delete: &types.Delete{
					TableName: new("main"), Key: rows.Item{rows.PK: row[rows.PK], rows.SK: row[rows.SK]},
				}}},
			})
			w.must(err)
		}
	}
	had := len(w.table.Requests())
	next := said(t, 1, "ana")
	next.envelope.SortAt = next.envelope.SortAt.Add(40 * 24 * time.Hour)
	for i := range 10 {
		next.envelope.Threading.Joins = append(next.envelope.Threading.Joins, "more"+strconv.Itoa(i))
	}
	next.envelope.Threading.Joins = next.envelope.Threading.Joins[:10]
	row, _ := w.stores(next)
	decided(t, row, "join", "back-again")
	if n := len(w.rows("RULES")); n != len(rules.Starting)+1 {
		t.Fatalf("there are %d rows of rules", n)
	}
	most := mostRows(w.table.Requests()[had:])
	t.Logf("the biggest transaction has %d rows", most)
	if most > 97 {
		t.Error("that is more than DATA-MODEL.md says")
	}
}
