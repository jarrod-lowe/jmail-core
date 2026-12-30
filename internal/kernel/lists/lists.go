// Package lists keeps the rows that say which threads are in each list, and what each month of a list adds up to.
// "Sync" in DATA-MODEL.md says what they are for. Nothing else writes them.
package lists

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// Labels is the name, in a thread's row, of the labels that are on the thread. It is a map, with an Entry for each.
const Labels = "labels"

// The labels that core's code has to name. Only core puts on All and Unread, which are worked out from the thread's row
// and aren't among its Labels.
const (
	Inbox  = "inbox"
	Trash  = "trash"
	Spam   = "spam"
	All    = "all"
	Unread = "unread"
)

// Entry is what a thread's row says of one label: who put it on, and when, in milliseconds.
func Entry(by string, at int64) types.AttributeValue {
	return &types.AttributeValueMemberM{Value: rows.Item{"by": rows.Text(by), "at": rows.Number(at)}}
}

// Update makes a thread's rows in lists, and their months, as the change makes the thread. The change must have read
// the thread's row, which was before, and must write after. There is no before for a new thread.
func Update(tx *commit.Tx, account, thread string, before, after rows.Item) error {
	// The old ones first. Where a row stays, the last write counts, and what is added to a month is the difference.
	for _, list := range of(before) {
		at, err := lastAt(before)
		if err != nil {
			return err
		}
		rev, ok := before[rows.Rev].(*types.AttributeValueMemberS)
		if !ok {
			return errors.New("a thread's row has no rev")
		}
		key := rows.ThreadInList(account, list, thread, at)
		tx.DeleteUnread(text(key[rows.PK]), text(key[rows.SK]))
		add(tx, account, list, at, map[string]int64{
			"total": -1, "unread": -unread(before), "fingerprint": -Fingerprint(thread, rev.Value),
		})
	}
	for _, list := range of(after) {
		at, err := lastAt(after)
		if err != nil {
			return err
		}
		tx.PutUnread(rows.ThreadInList(account, list, thread, at)) // it is as the thread's row says
		add(tx, account, list, at, map[string]int64{
			"total": 1, "unread": unread(after), "fingerprint": Fingerprint(thread, tx.Rev()),
		})
	}
	return nil
}

func add(tx *commit.Tx, account, list string, at time.Time, numbers map[string]int64) {
	key := rows.MonthKey(account, list, at)
	tx.Add(text(key[rows.PK]), text(key[rows.SK]), numbers)
}

// of is the lists that a thread is in, in order. A thread from before threads had labels is in none.
func of(thread rows.Item) []string {
	labels, _ := thread[Labels].(*types.AttributeValueMemberM)
	if labels == nil || len(labels.Value) == 0 {
		return nil
	}
	var lists []string
	for label := range labels.Value {
		lists = append(lists, label)
	}
	if labels.Value[Trash] == nil && labels.Value[Spam] == nil {
		lists = append(lists, All)
	}
	if unread(thread) == 1 {
		lists = append(lists, Unread)
	}
	slices.Sort(lists)
	return lists
}

// Fingerprint is a thread's part of the fingerprint of a month. The month's is the sum of them, modulo 2^64, so it
// doesn't matter that this has a sign. Clients work it out too, so it can't change.
func Fingerprint(thread, rev string) int64 {
	hash := sha256.Sum256([]byte(thread + "#" + rev))
	return int64(binary.BigEndian.Uint64(hash[:8])) //nolint:gosec // the sum wraps, as it should
}

// unread is 1 for an unread thread, to be counted.
func unread(thread rows.Item) int64 {
	if v, ok := thread["unread"].(*types.AttributeValueMemberBOOL); ok && v.Value {
		return 1
	}
	return 0
}

func lastAt(thread rows.Item) (time.Time, error) {
	if v, ok := thread["lastAt"].(*types.AttributeValueMemberN); ok {
		if ms, err := strconv.ParseInt(v.Value, 10, 64); err == nil {
			return time.UnixMilli(ms), nil
		}
	}
	return time.Time{}, errors.New("a thread's row has no time")
}

func text(value types.AttributeValue) string {
	if v, ok := value.(*types.AttributeValueMemberS); ok {
		return v.Value
	}
	return ""
}
