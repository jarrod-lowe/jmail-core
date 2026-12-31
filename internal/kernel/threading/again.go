package threading

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

const (
	maxRestored = 100 // messages of a thread, the newest
	keysAtOnce  = 90  // in a transaction. It has the thread and the log too, and can have 100 rows
)

// PointAgain points the keys of a thread's newest messages at it, where they lead to no other thread that counts. It is
// for a thread that is about to leave spam or trash. A message that started in spam pointed none, and other threads may
// have taken those of the rest.
//
// It is several changes, so make them before the thread moves: if one fails, the thread is still where it was, and this can
// be called again. Each is made only if ready says that the thread's row is still right for it, and they stop when it
// doesn't. The log is what the log says of each.
func PointAgain(
	ctx context.Context, client *dynamodb.Client, table, account, thread string, ready func(rows.Item) bool, log func() rows.Item,
	listeners commit.Listeners,
) error {
	keys, err := keysOf(ctx, client, table, account, thread)
	if err != nil {
		return err
	}
	for some := range slices.Chunk(keys, keysAtOnce) {
		stop := false
		err := commit.New(client, table, account, listeners).Do(ctx, func(ctx context.Context, tx *commit.Tx) error {
			f := New(client, table, account, tx, Message{})
			needs := []rows.Item{rows.ThreadKey(account, thread)}
			for _, k := range some {
				needs = append(needs, k.row(account))
			}
			if err := tx.Fetch(ctx, needs); err != nil {
				return err
			}
			row, err := f.get(ctx, rows.ThreadKey(account, thread))
			if err != nil {
				return err
			}
			if stop = !isThere(row) || !ready(row); stop {
				return nil
			}
			f.lives[thread], f.again = true, true // it will be
			for _, k := range some {
				f.message = k.message
				if k.weak {
					err = f.pointWeak(ctx, k.key, thread)
				} else {
					err = f.point(ctx, k.key, thread, k.reserve)
				}
				if err != nil {
					return err
				}
			}
			if f.pointed {
				tx.Log(log())
			}
			return nil
		})
		if err != nil || stop {
			return err
		}
	}
	return nil
}

// pointer is a key, and the message that points it at its thread.
type pointer struct {
	key     string
	weak    bool
	reserve bool // it is of a message that isn't among these
	message Message
}

// row is the key of its row.
func (p pointer) row(account string) rows.Item {
	if p.weak {
		return rows.WeakKey(account, p.message.Type, p.key)
	}
	return rows.StrongKey(account, p.message.Type, p.key)
}

// keysOf gives each key of a thread's newest messages once. A strong one is with the message whose own it is, if that is
// here, and any other with the newest that has it.
func keysOf(ctx context.Context, client *dynamodb.Client, table, account, thread string) ([]pointer, error) {
	messages, err := newestOf(ctx, client, table, account, thread)
	if err != nil {
		return nil, err
	}
	type name struct {
		kind, key string
		weak      bool
	}
	at := map[name]int{}
	var found []pointer
	add := func(p pointer) {
		n := name{p.message.Type, p.key, p.weak}
		i, there := at[n]
		switch {
		case !there:
			at[n] = len(found)
			found = append(found, p)
		case found[i].reserve && !p.reserve:
			found[i] = p
		}
	}
	for _, m := range messages {
		if own := m.Envelope.Threading.Own; own != "" {
			add(pointer{key: own, message: m})
		}
		for _, key := range m.joins() {
			add(pointer{key: key, reserve: true, message: m})
		}
		if weak := m.Envelope.Threading.Weak; weak != nil {
			add(pointer{key: weak.Key, weak: true, message: m})
		}
	}
	return found, nil
}

// newestOf gives a thread's newest messages, the newest first, with only what their keys need.
func newestOf(ctx context.Context, client *dynamodb.Client, table, account, thread string) ([]Message, error) {
	reply, err := client.Query(ctx, &dynamodb.QueryInput{
		TableName: &table, KeyConditionExpression: aws.String(rows.PK + " = :pk AND " + rows.SK + " BETWEEN :from AND :to"),
		ExpressionAttributeValues: rows.Item{
			":pk": rows.Text(rows.ThreadPartition(account, thread)), ":from": rows.Text("M#"), ":to": rows.Text("M#~"), // ~ is after every digit
		},
		ScanIndexForward: aws.Bool(false), ConsistentRead: aws.Bool(true), Limit: aws.Int32(maxRestored),
	})
	if err != nil {
		return nil, fmt.Errorf("read a thread's messages: %w", err)
	}
	keys := make([]rows.Item, len(reply.Items))
	times := map[string]int64{}
	for i, member := range reply.Items {
		ms, id, _ := strings.Cut(strings.TrimPrefix(text(member[rows.SK]), "M#"), "#")
		at, err := strconv.ParseInt(ms, 10, 64)
		if err != nil {
			return nil, errors.New("the position of a message isn't one")
		}
		times[id], keys[i] = at, rows.MessageKey(account, id)
	}
	found, err := rows.ReadBatch(ctx, client, table, keys, []string{rows.PK, "type", threadName, "threading"})
	if err != nil {
		return nil, fmt.Errorf("a thread's messages: %w", err)
	}
	var messages []Message
	for _, row := range found {
		if text(row[threadName]) != thread {
			continue // it has gone since the query, or is in another thread now
		}
		m := Message{ID: strings.TrimPrefix(text(row[rows.PK]), rows.MessagePartition(account, "")), Type: text(row["type"])}
		m.Envelope.SortAt = time.UnixMilli(times[m.ID])
		m.Envelope.Threading = threadingOf(row["threading"])
		messages = append(messages, m)
	}
	slices.SortFunc(messages, func(a, b Message) int {
		return cmp.Or(b.Envelope.SortAt.Compare(a.Envelope.SortAt), cmp.Compare(b.ID, a.ID))
	})
	return messages, nil
}

// threadingOf reads the keys in the row of a message, as intake writes them.
func threadingOf(value types.AttributeValue) contract.Threading {
	stored := fields(value)
	threading := contract.Threading{Own: text(stored["own"])}
	for _, key := range list(stored["joins"]) {
		threading.Joins = append(threading.Joins, text(key))
	}
	if key := text(fields(stored["weak"])["key"]); key != "" {
		threading.Weak = &contract.Weak{Key: key}
	}
	return threading
}
