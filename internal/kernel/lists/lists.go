// Package lists keeps the rows that say which threads are in each list, what each month of a list adds up to, and when each
// thread's timer comes.
// "Sync" in DATA-MODEL.md says what they are for. Nothing else writes them.
package lists

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/labels"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// Labels is the name, in a thread's row, of the labels that are on the thread. It is a map, with an Entry for each.
const Labels = "labels"

// Who put a label on, if it wasn't a rule, which its ID says.
const (
	ByCore = "core"
	ByYou  = "you" // a person with access to the account
)

// Entry is what a thread's row says of one label: who put it on, and when, in milliseconds.
func Entry(by string, at int64) types.AttributeValue { return entry(by, at, "") }

func entry(by string, at int64, from string) types.AttributeValue {
	e := rows.Item{"by": rows.Text(by), "at": rows.Number(at)}
	if from != "" {
		e["from"] = rows.Text(from)
	}
	return &types.AttributeValueMemberM{Value: e}
}

// Place is the label that is a thread's place. A thread from before threads had labels has none.
func Place(thread rows.Item) string {
	for label := range on(thread) {
		if labels.IsPlace(label) {
			return label
		}
	}
	return ""
}

// PlaceBy is who put the thread in its place: ByYou, ByCore, or the ID of a rule.
func PlaceBy(thread rows.Item) string {
	entry, _ := on(thread)[Place(thread)].(*types.AttributeValueMemberM)
	if entry == nil {
		return ""
	}
	return text(entry.Value["by"])
}

// Move gives a thread's row with another place, and leaves the one that it gets as it was. It says who moved the thread,
// when, and from where. The thread's timer goes: see "Moving a thread cancels its timer" in RULES.md.
func Move(thread rows.Item, place, by string, at int64) rows.Item {
	was := Place(thread)
	now := rows.Item{place: entry(by, at, was)}
	for label, value := range on(thread) {
		if label != was && label != place {
			now[label] = value
		}
	}
	return WithTimer(with(thread, now), "")
}

// timer is the name, in a thread's row, of its timer. It is a map, with the date and the place to go to then.
const timer = "timer"

// Timer is when a thread comes back, and where to.
type Timer struct {
	Day  string // such as 2027-01-08, in the account's time zone
	Next string // the ID of a place
}

// TimerOf is the thread's timer, or nil if it has none.
func TimerOf(thread rows.Item) *Timer {
	if v, ok := thread[timer].(*types.AttributeValueMemberM); ok {
		return &Timer{Day: text(v.Value["date"]), Next: text(v.Value["next"])}
	}
	return nil
}

// WithTimer gives a thread's row with a timer for this day in place of any that it has, or with none for no day. It leaves the
// row that it gets as it was.
func WithTimer(thread rows.Item, day string) rows.Item {
	thread = maps.Clone(thread)
	delete(thread, timer)
	if day != "" {
		thread[timer] = &types.AttributeValueMemberM{Value: rows.Item{"date": rows.Text(day), "next": rows.Text(labels.AfterTimer())}}
	}
	return thread
}

// dayOf is the day of the thread's timer, or empty.
func dayOf(thread rows.Item) string {
	if t := TimerOf(thread); t != nil {
		return t.Day
	}
	return ""
}

// Has says whether the label is on the thread.
func Has(thread rows.Item, label string) bool { return on(thread)[label] != nil }

// Others are the IDs of the labels that are on the thread, less its place, in order.
func Others(thread rows.Item) []string {
	ids := slices.DeleteFunc(slices.Collect(maps.Keys(on(thread))), labels.IsPlace)
	slices.Sort(ids)
	return ids
}

// takenOff is, in a thread's row, a list of the IDs of the labels that somebody took off by hand. No rule puts those back.
const takenOff = "takenOff"

// IsTakenOff says whether somebody took the label off by hand, and nobody put it on by hand since.
func IsTakenOff(thread rows.Item, label string) bool {
	return slices.ContainsFunc(offIn(thread), func(v types.AttributeValue) bool { return text(v) == label })
}

func offIn(thread rows.Item) []types.AttributeValue {
	if v, ok := thread[takenOff].(*types.AttributeValueMemberL); ok {
		return v.Value
	}
	return nil
}

// PutOn gives a thread's row with a label that isn't a place, and leaves the one that it gets as it was.
func PutOn(thread rows.Item, label, by string, at int64) rows.Item {
	now := rows.Item{}
	maps.Copy(now, on(thread))
	now[label] = Entry(by, at)
	thread = with(thread, now)
	if by == ByYou && IsTakenOff(thread, label) {
		off := slices.DeleteFunc(slices.Clone(offIn(thread)), func(v types.AttributeValue) bool { return text(v) == label })
		thread[takenOff] = &types.AttributeValueMemberL{Value: off}
		if len(off) == 0 {
			delete(thread, takenOff)
		}
	}
	return thread
}

// TakeOff gives a thread's row without a label that is on it and isn't a place, and leaves the one that it gets as it was.
func TakeOff(thread rows.Item, label, by string) rows.Item {
	now := maps.Clone(on(thread))
	delete(now, label)
	thread = with(thread, now)
	if by == ByYou && !IsTakenOff(thread, label) {
		thread[takenOff] = &types.AttributeValueMemberL{Value: append(slices.Clone(offIn(thread)), rows.Text(label))}
	}
	return thread
}

// IsByHand says whether a label that is on the thread was put there by hand.
func IsByHand(thread rows.Item, label string) bool {
	entry, ok := on(thread)[label].(*types.AttributeValueMemberM)
	return ok && text(entry.Value["by"]) == ByYou
}

func with(thread, labels rows.Item) rows.Item {
	thread = maps.Clone(thread)
	thread[Labels] = &types.AttributeValueMemberM{Value: labels}
	return thread
}

// MaxOwn is the most of the account's own labels that a thread can have.
const MaxOwn = 9

// Own is how many of the account's own labels a thread has, the deleted ones too.
func Own(thread rows.Item) (count int) {
	for label := range on(thread) {
		if !labels.Is(label) {
			count++
		}
	}
	return count
}

// Update makes a thread's rows in lists, their months, and the row of its timer, as the change makes the thread. The change must have read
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
	if was, is := dayOf(before), dayOf(after); was != is {
		if was != "" {
			key := rows.DueKey(account, was, thread)
			tx.DeleteUnread(text(key[rows.PK]), text(key[rows.SK]))
		}
		if is != "" {
			tx.PutUnread(rows.DueKey(account, is, thread))
		}
	}
	return nil
}

func add(tx *commit.Tx, account, list string, at time.Time, numbers map[string]int64) {
	key := rows.MonthKey(account, list, at)
	tx.Add(text(key[rows.PK]), text(key[rows.SK]), numbers)
}

// of is the lists that a thread is in, in order. In trash or spam that is only the one of its place, and its other labels
// stay on it for when it leaves. A thread from before threads had labels is in none.
func of(thread rows.Item) []string {
	on := on(thread)
	if len(on) == 0 {
		return nil
	}
	if place := Place(thread); place == labels.Trash || place == labels.Spam {
		return []string{place}
	}
	lists := append(slices.Collect(maps.Keys(on)), labels.All)
	if unread(thread) == 1 {
		lists = append(lists, labels.Unread)
	}
	slices.Sort(lists)
	return lists
}

// on is the labels that are on a thread, each with its entry.
func on(thread rows.Item) rows.Item {
	if v, ok := thread[Labels].(*types.AttributeValueMemberM); ok {
		return v.Value
	}
	return nil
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
