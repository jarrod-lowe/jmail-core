package intake

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/repeats"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// This file changes what a message says that a person wrote here. "Changing a note" in CLIENT-NEEDS.md describes it.

// What a change can be refused for, besides a repeats.ErrKeyUsed and what Changing.Refusal says.
var (
	ErrNotThere   = errors.New("there is no such message")
	ErrNotWritten = errors.New("nobody wrote the message here")
	ErrNewer      = errors.New("the message was changed since")
)

// Changing is what a person makes a message say. Its User is who changes it, and it wants no thread.
type Changing struct {
	Writing
	Message string // its ID
	From    string // the version of its content that the person started from
}

// Change makes a message that a person wrote say this, and nothing else of it changes. If it says so already, nothing does. The
// listeners hear of its thread. As with Save, the same request again changes nothing, for as long as the request is known. It gives
// the version that the request made then, also if somebody changed the message since. A commit.ErrConflict means that nothing was
// saved. After any other error that isn't above, the message may have been changed, and it can be called again.
func (i *Intake) Change(ctx context.Context, listeners commit.Listeners, c Changing) (Committed, error) {
	request, err := repeats.Hash(struct{ Call, Message, From, Subject, Text string }{"message", c.Message, c.From, c.Subject, c.Text})
	if err != nil {
		return Committed{}, errors.New("a change of a message can't be hashed") // the cause could have a part of it
	}
	d := delivery{Intake: i, audience: contract.AudienceAccount, message: c.Message, saved: &saved{Writing: c.Writing, request: request}}
	// The commit checks this again. Here it is so that what a refused request says isn't left in a file.
	before, message, err := d.readBefore(ctx)
	if err != nil {
		return Committed{}, err
	}
	repeat, err := d.mayChange(before, message, c.From)
	if err != nil {
		return Committed{}, err
	}
	content, err := d.write()
	if err != nil {
		return Committed{}, err
	}
	committed, err := d.commitSave(ctx, listeners, content, !repeat && d.saved.version != c.From,
		func(ctx context.Context, tx *commit.Tx) (string, error) { return d.change(ctx, tx, c) })
	if err == nil && d.added {
		slog.InfoContext(ctx, "changed a message", "message", d.message)
	}
	return committed, err
}

// mayChange says whether the request came before, or gives the error if it can't be.
func (d *delivery) mayChange(request, message rows.Item, from string) (repeat bool, err error) {
	switch {
	case message == nil:
		return false, ErrNotThere
	case !WrittenHere(message):
		return false, ErrNotWritten
	}
	repeat, err = repeats.Is(request, d.saved.request, d.now())
	switch {
	case err != nil || repeat:
		return repeat, err
	case d.saved.Refusal != nil:
		return false, d.saved.Refusal
	case versionOf(message) != from:
		return false, ErrNewer
	}
	return false, nil
}

// WrittenHere says whether this is the row of a private message that a person wrote here. Only those can be changed.
func WrittenHere(message rows.Item) bool {
	return message[saves] != nil && text(message["audience"]) == string(contract.AudienceAccount)
}

// change is one attempt at the transaction. It gives the message's thread.
func (d *delivery) change(ctx context.Context, tx *commit.Tx, c Changing) (string, error) {
	d.added, d.saved.file = false, nil
	request, err := get(ctx, tx, rows.RequestKey(d.account, d.saved.Key))
	if err != nil {
		return "", err
	}
	message, err := get(ctx, tx, rows.MessageKey(d.account, d.message))
	if err != nil {
		return "", err
	}
	repeat, err := d.mayChange(request, message, c.From)
	if err != nil {
		return "", err
	}
	if repeat {
		d.saved.version = text(request[madeVersion])
		return d.storedBefore(message)
	}
	d.putRequest(tx)
	if d.saved.version == c.From { // it says so already
		tx.Log(rows.Item{"at": rows.Number(d.now().UnixMilli()), "who": rows.Text("user#" + c.User)})
		return d.storedBefore(message)
	}

	id := text(message[threadID])
	before, err := get(ctx, tx, rows.ThreadKey(d.account, id))
	if err != nil || before == nil {
		return "", errOr(err, "a message's thread isn't there")
	}
	d.takeFrom(message)
	d.saved.save, d.saved.edited, d.saved.editor = d.saved.save+1, d.now().UTC(), c.User
	if d.saved.file, err = d.keep(id); err != nil {
		return "", err
	}
	if message["content"], err = fileValue(d.files[0], ""); err != nil {
		return "", err
	}
	message["contractVersion"] = rows.Number(contract.Version)
	for name, value := range map[string]string{"title": d.envelope.Title, "preview": d.envelope.Preview} {
		if message[name] = rows.Text(value); value == "" { // as in the row of a new one
			delete(message, name)
		}
	}
	message["envelope"], message[saves] = rows.Text(d.kept), rows.Number(d.saved.save)
	message[editedAt], message[editedBy] = rows.Text(d.saved.edited.Format(time.RFC3339Nano)), rows.Text(d.saved.editor)
	// It never gets fewer, as those of an older version stay in the index for a moment, and a search misses some if this is too low.
	if more := d.vectors - numberOf(message[vectors]); more > 0 {
		message[vectors] = rows.Number(d.vectors)
		day := rows.VectorsKey(d.account, d.envelope.SortAt)
		tx.Add(text(day[rows.PK]), text(day[rows.SK]), map[string]int64{vectors: more})
	}
	tx.Put(message)

	after := maps.Clone(before)
	after["contentRev"] = rows.Text(tx.Rev())
	if at := rows.Position(d.envelope.SortAt, d.message); after[onlyPrivate] != nil { // otherwise a list shows none of it: see isQuiet
		if text(after[first]) == at {
			after["subject"] = rows.Text(d.envelope.Title)
		}
		if text(after[last]) == at {
			after["preview"] = rows.Text(d.envelope.Preview)
		}
	}
	tx.Put(after)
	if err := lists.Update(tx, d.account, id, before, after); err != nil {
		return "", err
	}
	d.log(tx, id, &types.AttributeValueMemberM{Value: rows.Item{
		"name": rows.Text("message.changed"), "type": rows.Text(d.kind),
		"messageId": rows.Text(d.message), "threadId": rows.Text(id),
	}})
	d.added = true
	return id, nil
}
