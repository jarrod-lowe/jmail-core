// Package threading finds the thread that a message belongs in, by the keys that its type gave it, and points those keys
// at the thread it went in. "How core finds the thread" in TYPE-CONTRACT.md describes it.
//
// Its errors never hold a key or an address.
package threading

import (
	"cmp"
	"context"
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
	"github.com/jarrod-lowe/jmail-core/internal/kernel/labels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// The names in the rows of keys. A strong key's row has the first three. A weak key's has only the list, and
// each thing in that has the first two and the time of the message.
const (
	threadName   = "thread"
	messageName  = "message"  // the one that pointed the key at the thread
	reservedName = "reserved" // it is a key of another message, which core hasn't seen
	listName     = "threads"  // the newest first
	atName       = "at"
)

const maxWeak = 10

// Message is a message that is being stored.
type Message struct {
	ID       string
	Type     string
	Envelope contract.Envelope
}

// suspect is whether its type thinks that it is forged or spam. Then its keys count for nothing.
func (m Message) suspect() bool { return m.Envelope.Variables[contract.VariableSuspect] == true }

// joins are the keys of other messages, each once.
func (m Message) joins() []string {
	var joins []string
	for _, key := range m.Envelope.Threading.Joins {
		if key != m.Envelope.Threading.Own && !slices.Contains(joins, key) {
			joins = append(joins, key)
		}
	}
	return joins
}

// Finder finds threads, and points keys at them, in one attempt at a change.
type Finder struct {
	client         *dynamodb.Client
	table, account string
	tx             *commit.Tx
	message        Message
	lives          map[string]bool // whether the keys that lead to each thread count
	own            []string        // the addresses that the account holds, once they were needed
	ownRead        bool
	again          bool   // the message isn't a new one, and takes no key from another thread
	pointed        bool   // it has written the row of a key
	inSpam         string // the first thread in spam that a key led to
}

// New makes a Finder for one message. The client's credentials are what limit it to the account.
func New(client *dynamodb.Client, table, account string, tx *commit.Tx, message Message) *Finder {
	return &Finder{client: client, table: table, account: account, tx: tx, message: message, lives: map[string]bool{}}
}

// Found is where a message's keys lead. Any of these can be missing.
type Found struct {
	Thread string // it isn't in spam. If there is none, the message needs a new one
	Other  string // another that isn't in spam, so that somebody can merge them later. The change hasn't read its row
	InSpam string // one in spam, only if there is no Thread
}

// Find gives the thread that the message's keys lead to. Those that lead to one in spam only count if none leads to another.
func (f *Finder) Find(ctx context.Context) (Found, error) {
	thread, other, err := f.find(ctx)
	if err != nil {
		return Found{}, err
	}
	found := Found{Thread: thread, Other: other}
	if thread == "" {
		found.InSpam = f.inSpam
	}
	return found, nil
}

func (f *Finder) find(ctx context.Context) (thread, other string, err error) {
	e := f.message.Envelope
	// A message from the account is put where its writer asks, and never where its keys lead.
	if e.Direction != contract.DirectionIn || f.message.suspect() {
		return "", "", nil
	}
	keys := f.message.joins()
	if e.Threading.Own != "" { // it leads somewhere if a reply came first
		keys = slices.Insert(keys, 0, e.Threading.Own)
	}
	for _, key := range keys {
		to, err := f.follow(ctx, key)
		if err != nil {
			return "", "", err
		}
		switch {
		case to == "" || to == thread:
		case thread != "":
			live, err := f.live(ctx, to)
			if err != nil {
				return "", "", err
			}
			if live {
				return thread, to, nil
			}
		default:
			if thread, err = f.choose(ctx, to); err != nil {
				return "", "", err
			}
		}
	}
	if thread == "" && e.Threading.Weak != nil && e.Threading.Weak.Search {
		thread, err = f.search(ctx, *e.Threading.Weak)
	}
	return thread, "", err
}

// MayJoin says whether the message may join a thread that has this row. No rule can change that. Which mail joins a thread
// in spam is for the rules (the owner, 2026-12-31).
func (f *Finder) MayJoin(thread rows.Item) bool { return !f.message.suspect() && isThere(thread) }

// follow gives the thread that a strong key leads to, which may have gone, or nothing.
func (f *Finder) follow(ctx context.Context, key string) (string, error) {
	row, err := f.get(ctx, rows.StrongKey(f.account, f.message.Type, key))
	if err != nil || row == nil {
		return "", err
	}
	if reserved(row) {
		// Anybody can reserve a key that they know of, so that alone isn't enough to join them.
		shared, err := f.share(ctx, text(row[messageName]))
		if err != nil || !shared {
			return "", err
		}
	}
	return text(row[threadName]), nil
}

// search gives the newest thread that a weak key leads to and that will do, or nothing.
func (f *Finder) search(ctx context.Context, weak contract.Weak) (string, error) {
	row, err := f.get(ctx, rows.WeakKey(f.account, f.message.Type, weak.Key))
	if err != nil {
		return "", err
	}
	within := time.Duration(weak.WithinDays) * 24 * time.Hour
	for _, one := range entries(row) {
		// By when the messages came, not by the clock, so that messages sent to core again join in the same way.
		if f.message.Envelope.SortAt.Sub(time.UnixMilli(one.at)).Abs() > within {
			continue
		}
		if weak.SharedParticipant {
			shared, err := f.share(ctx, one.message)
			if err != nil {
				return "", err
			}
			if !shared {
				continue
			}
		}
		if thread, err := f.choose(ctx, one.thread); err != nil || thread != "" {
			return thread, err
		}
	}
	return "", nil
}

// Point points the message's keys at the thread that it went in, so that others find it.
func (f *Finder) Point(ctx context.Context, thread string) error {
	if f.message.suspect() { // or it could catch a real message, by using its key first
		return nil
	}
	f.lives[thread] = true // though a new one isn't stored yet
	threading := f.message.Envelope.Threading
	if threading.Own != "" {
		if err := f.point(ctx, threading.Own, thread, false); err != nil {
			return err
		}
	}
	for _, key := range f.message.joins() {
		if err := f.point(ctx, key, thread, true); err != nil {
			return err
		}
	}
	if threading.Weak != nil {
		return f.pointWeak(ctx, threading.Weak.Key, thread)
	}
	return nil
}

// point leaves a key that leads to a live thread. But a new message takes its own key from one that reserved it.
func (f *Finder) point(ctx context.Context, key, thread string, reserve bool) error {
	item := rows.StrongKey(f.account, f.message.Type, key)
	row, err := f.get(ctx, item)
	if err != nil {
		return err
	}
	if row != nil && (reserve || !reserved(row) || f.again && text(row[threadName]) != thread) {
		live, err := f.live(ctx, text(row[threadName]))
		if err != nil || live {
			return err
		}
	}
	item[threadName], item[messageName] = rows.Text(thread), rows.Text(f.message.ID)
	if reserve {
		item[reservedName] = &types.AttributeValueMemberBOOL{Value: true}
	}
	f.tx.Put(item)
	f.pointed = true
	return nil
}

func (f *Finder) pointWeak(ctx context.Context, key, thread string) error {
	item := rows.WeakKey(f.account, f.message.Type, key)
	row, err := f.get(ctx, item)
	if err != nil {
		return err
	}
	list := entries(row)
	mine := entry{thread: thread, message: f.message.ID, at: f.message.Envelope.SortAt.UnixMilli()}
	if n := slices.IndexFunc(list, func(e entry) bool { return e.thread == thread }); n >= 0 {
		if list[n].at > mine.at || list[n] == mine {
			return nil // this message is an older one that came late, or the key is as it should be
		}
		list = slices.Delete(list, n, n+1)
	}
	list = append(list, mine)
	slices.SortStableFunc(list, func(a, b entry) int { return cmp.Compare(b.at, a.at) })
	values := []types.AttributeValue{}
	for _, e := range list[:min(len(list), maxWeak)] {
		values = append(values, &types.AttributeValueMemberM{Value: rows.Item{
			threadName: rows.Text(e.thread), messageName: rows.Text(e.message), atName: rows.Number(e.at),
		}})
	}
	item[listName] = &types.AttributeValueMemberL{Value: values}
	f.tx.Put(item)
	f.pointed = true
	return nil
}

// choose gives the thread if it is there and not in spam, and nothing if not. The change is saved only if that is still so.
func (f *Finder) choose(ctx context.Context, thread string) (string, error) {
	row, err := f.get(ctx, rows.ThreadKey(f.account, thread))
	if err != nil {
		return "", err
	}
	if f.lives[thread] = isLive(row); !f.lives[thread] {
		if f.inSpam == "" && isThere(row) {
			f.inSpam = thread
		}
		return "", nil
	}
	return thread, nil
}

// live says whether a thread that the message doesn't go in is there and not in spam. The change doesn't rely on it, which
// would cost it a check for each: a thread that goes a moment later leaves keys behind anyway, and they count as absent.
func (f *Finder) live(ctx context.Context, thread string) (bool, error) {
	if live, ok := f.lives[thread]; ok {
		return live, nil
	}
	row, err := f.read(ctx, rows.ThreadKey(f.account, thread), "#pk, #purging, #labels", map[string]string{
		"#pk": rows.PK, "#purging": purging, "#labels": lists.Labels,
	})
	if err != nil {
		return false, err
	}
	f.lives[thread] = isLive(row)
	return f.lives[thread], nil
}

// purging is what the row of a thread has while it is being deleted for good.
const purging = "purging"

// isLive says whether keys that lead to a thread count. Those of one in spam don't, so that nobody can hide real mail by
// getting a thread marked as spam first. A rule can still join a message to one.
func isLive(thread rows.Item) bool { return isThere(thread) && lists.Place(thread) != labels.Spam }

func isThere(thread rows.Item) bool { return len(thread) > 0 && thread[purging] == nil }

// share says whether the message and a stored one have a participant in common, besides the account itself. The stored
// one's never change, so the change needn't check them.
func (f *Finder) share(ctx context.Context, message string) (bool, error) {
	stored, err := f.read(ctx, rows.MessageKey(f.account, message), "#participants, #delivered", map[string]string{
		"#participants": "participants", "#delivered": "deliveredTo",
	})
	if err != nil {
		return false, err
	}
	theirs := map[contract.Address]bool{}
	for _, p := range list(stored["participants"]) {
		address := fields(fields(p)["address"])
		theirs[contract.Address{Kind: text(address["kind"]), Value: text(address["value"])}] = true
	}
	delivered := slices.Clone(f.message.Envelope.DeliveredTo)
	for _, address := range list(stored["deliveredTo"]) {
		delivered = append(delivered, text(address))
	}
	for _, p := range f.message.Envelope.Participants {
		if !theirs[p.Address] || slices.Contains(delivered, p.Address.Value) {
			continue
		}
		if own, err := f.isOwn(ctx, p.Address); err != nil || !own {
			return err == nil, err
		}
	}
	return false, nil
}

// isOwn says whether the account holds an address, by itself or with all of its domain.
func (f *Finder) isOwn(ctx context.Context, address contract.Address) (bool, error) {
	if !f.ownRead {
		pages := dynamodb.NewQueryPaginator(f.client, &dynamodb.QueryInput{
			TableName: &f.table, ConsistentRead: aws.Bool(true), KeyConditionExpression: aws.String(rows.PK + " = :pk"),
			ExpressionAttributeValues: rows.Item{":pk": rows.Text(rows.OwnPartition(f.account))},
		})
		for pages.HasMorePages() {
			page, err := pages.NextPage(ctx)
			if err != nil {
				return false, fmt.Errorf("read an account's addresses: %w", err)
			}
			for _, item := range page.Items {
				f.own = append(f.own, text(item[rows.SK]))
			}
		}
		f.ownRead = true
	}
	return slices.ContainsFunc(f.own, func(own string) bool {
		kind, value, _ := strings.Cut(own, "#")
		domain, whole := strings.CutPrefix(value, "*@")
		return kind == address.Kind && (value == address.Value || whole && strings.HasSuffix(address.Value, "@"+domain))
	}), nil
}

// get reads a row that the change relies on.
func (f *Finder) get(ctx context.Context, key rows.Item) (rows.Item, error) {
	return f.tx.Get(ctx, text(key[rows.PK]), text(key[rows.SK]))
}

// read reads parts of a row that the change doesn't rely on.
func (f *Finder) read(ctx context.Context, key rows.Item, parts string, names map[string]string) (rows.Item, error) {
	reply, err := f.client.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: &f.table, Key: key, ConsistentRead: aws.Bool(true),
		ProjectionExpression: &parts, ExpressionAttributeNames: names,
	})
	if err != nil {
		return nil, fmt.Errorf("read a row to find a thread: %w", err)
	}
	return reply.Item, nil
}

// entry is one thread that a weak key leads to.
type entry struct {
	thread, message string
	at              int64
}

func entries(row rows.Item) []entry {
	var found []entry
	for _, value := range list(row[listName]) {
		one := fields(value)
		at, _ := one[atName].(*types.AttributeValueMemberN)
		if at == nil {
			continue
		}
		if ms, err := strconv.ParseInt(at.Value, 10, 64); err == nil {
			found = append(found, entry{text(one[threadName]), text(one[messageName]), ms})
		}
	}
	return found
}

func reserved(row rows.Item) bool { return row[reservedName] != nil }

func fields(value types.AttributeValue) rows.Item {
	if v, ok := value.(*types.AttributeValueMemberM); ok {
		return v.Value
	}
	return nil
}

func list(value types.AttributeValue) []types.AttributeValue {
	if v, ok := value.(*types.AttributeValueMemberL); ok {
		return v.Value
	}
	return nil
}

func text(value types.AttributeValue) string {
	if v, ok := value.(*types.AttributeValueMemberS); ok {
		return v.Value
	}
	return ""
}
