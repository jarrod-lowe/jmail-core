package intake

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/labels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	registered "github.com/jarrod-lowe/jmail-core/internal/kernel/modules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownlabels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownrules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threading"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/unread"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// maxLooks is how many threads the rules can look at, besides the one that the message is in and the one that its keys lead
// to. The change is saved only if each is still as it was, and there is room for these: see "Commits" in DATA-MODEL.md.
const maxLooks = 2

// placing is what the rules have decided so far about where a new message goes, in one attempt at the transaction. With the
// rules for a thread, whose time has come or that has moved, it is about that, and there is no message.
type placing struct {
	*delivery
	tx     *commit.Tx
	event  string // what the rules run on
	finder *threading.Finder
	own    ownrules.Lists // the account's rules, once they were needed
	fresh  string         // the ID of a new thread, if the message starts one

	found  *threading.Found // where the message's keys lead, once a rule asked
	thread string           // the one that the message is in, once a rule joined it to one
	place  string           // the one that its thread is in, once it has one
	had    *lists.Timer     // the one that its thread had, until a rule moves the thread. With the rules for when time comes, the one that came
	timer  *lists.Timer     // the one that a rule set
	at     time.Time        // when what the rules run on happened
	// The rules that decided, or core.
	threadBy, placeBy string
	read              bool // whether a rule marked the message read. Only one that came in can be unread
	labels            map[string]labelling
	again             bool // whether the message was there, and only its thread's place is to be decided
	cut               bool // whether the message has more participants than the envelope here does
	readBy            string
	senderKind        contract.SenderKind // what the message's type said, or a rule. Empty if nothing did
	senderKindBy      string
	about             *contract.About // what a rule said that the message is about, or nil
	looked            map[string]bool // the threads that rules looked at, less those that were free then

	// With the rules for a thread:
	row, before rows.Item // the thread as the change leaves it without these rules, and as it was before the change
	movedBy     string    // who moved it, as rules have it
	marked      bool      // whether somebody marked it read or unread in the same change
	timed       bool      // whether somebody set its timer in the same change
	unread      *bool     // whether a rule marked it unread, or read, or nil if none did
}

// modules are what a rule can run, by name, as the registry has them, and actions what it can do. What a type found out itself
// is in ofType. "Built-in modules" in MODULES.md and "Actions" in RULES.md describe them. The engine has checked that the
// arguments that the rule has are there. The comment on each action says which arguments it takes, and which values it gives.
var (
	modules = func() map[string]func(*placing, context.Context, rules.Values) (rules.Values, error) {
		all := map[string]func(*placing, context.Context, rules.Values) (rules.Values, error){}
		for _, m := range registered.All {
			all[m.Module] = func(p *placing, ctx context.Context, args rules.Values) (rules.Values, error) {
				return m.Run(p, ctx, args)
			}
		}
		return all
	}()
	actions = map[string]func(p *placing, ctx context.Context, by string, args rules.Values) (rules.Values, error){
		"joinThread": (*placing).join, "moveThread": (*placing).move, "setMessage": (*placing).set,
		"labelThread": (*placing).putOn, "unlabelThread": (*placing).takeOff, "setThread": (*placing).setThread,
		"setTimer": (*placing).setTimer,
	}
)

// placed runs the rules. Whatever they do, the message has a thread after it, and that a place.
func (d *delivery) placed(ctx context.Context, tx *commit.Tx, finder *threading.Finder) (*placing, error) {
	event := ownrules.Arrives
	if d.saved != nil {
		event = ownrules.Saved
	}
	p := &placing{delivery: d, tx: tx, event: event, finder: finder, fresh: strings.ToLower(rand.Text()), at: d.now(),
		senderKind: d.envelope.SenderKind, labels: map[string]labelling{}, looked: map[string]bool{}}
	if p.hasRules() {
		var err error
		if p.own, err = ownrules.Running(ctx, tx, d.dynamo, d.table, d.account); err != nil {
			return nil, err
		}
	}
	crashed, err := p.runAll(ctx)
	if err != nil {
		return nil, err
	}
	if crashed {
		p.read, p.senderKind, p.about = false, d.envelope.SenderKind, nil
	}
	if crashed || p.thread == "" || p.place == "" {
		p.thread, p.threadBy = p.fresh, lists.ByCore
		p.place, p.placeBy = labels.Inbox, lists.ByCore
		p.labels, p.timer = nil, nil
	}
	return p, nil
}

// PlaceAgain gives a thread's row with the thread where these messages take it, as though they had come in just now, in
// this order, by these rules of the account. Somebody moved the thread, and hadn't seen them. "Moving a thread that has just
// changed" in ORGANISING.md says why. The rules decide only about its place and its timer, and the change must have read the thread's row.
// To the rules, now is when each message came.
// The messages are the parts of their rows in PlaceAgainNeeds. looked has the threads that the rules of this change look at, as
// all of them share a transaction.
func PlaceAgain(
	ctx context.Context, tx *commit.Tx, own []rules.Rule, account, id string, thread rows.Item, messages []rows.Item,
	looked map[string]bool, at time.Time,
) (rows.Item, error) {
	for _, message := range messages {
		d := &delivery{
			Intake: &Intake{account: account, now: func() time.Time { return at }}, message: strings.TrimPrefix(text(message[rows.PK]), rows.MessagePartition(account, "")),
			kind: text(message["type"]), envelope: envelopeOf(message), gave: resultsOf(message),
		}
		was := lists.Place(thread)
		p := &placing{delivery: d, tx: tx, event: ownrules.Arrives, own: ownrules.Lists{ownrules.Arrives: own}, found: &threading.Found{Thread: id},
			thread: id, place: was, had: lists.TimerOf(thread), at: cameAt(message, at), again: true, looked: looked,
			senderKind: d.envelope.SenderKind,
			cut:        int64(len(list(message["participants"]))) < numberOf(message[participantCountName])}
		crashed, err := p.runAll(ctx)
		if err != nil {
			return nil, err
		}
		if crashed {
			p.place, p.placeBy, p.timer = labels.Inbox, lists.ByCore, nil
		}
		thread = p.moved(thread)
	}
	return thread, nil
}

// cameAt is when a message came, or this if its row can't say.
func cameAt(message rows.Item, or time.Time) time.Time {
	at, err := time.Parse(time.RFC3339Nano, text(message["sortAt"]))
	if err != nil {
		return or
	}
	return at
}

// moved gives a thread's row with the place and the timer that the rules decided. It leaves the one that it gets as it was.
func (p *placing) moved(thread rows.Item) rows.Item {
	if p.place != lists.Place(thread) {
		thread = lists.Move(thread, p.place, p.placeBy, p.now().UnixMilli())
	}
	if p.timer != nil { // also if the rule that moved the thread came after the one that set it
		thread = lists.WithTimer(thread, p.timer)
	}
	return thread
}

// AtItsTime gives a thread's row as the rules of the account leave it, now that its timer has come. That timer is gone then,
// also if no rule moved the thread, unless one set another. If one did, the rules for a thread that moved run too. The change must have read the
// thread's row. A rule that has something unknown in it ends there, and the others still count. But if the code crashes, this is
// an error, so that the thread doesn't lose its timer.
func AtItsTime(
	ctx context.Context, tx *commit.Tx, own ownrules.Lists, account, id string, thread rows.Item, at time.Time,
) (rows.Item, error) {
	p := forThread(tx, ownrules.TimeComes, account, id, thread, thread, map[string]bool{}, at)
	crashed, err := p.run(ctx, own[ownrules.TimeComes], "")
	if err != nil {
		return nil, err
	}
	if crashed {
		return nil, errors.New("the rules crashed")
	}
	after, err := p.changed(ctx, lists.WithTimer(thread, nil))
	if err != nil {
		return nil, err
	}
	return Moved{Account: account, Thread: id, Before: thread, After: after, Looked: p.looked, At: at}.Run(ctx, tx, own)
}

// Moved is a thread after a change that may have moved it. "After a thread moves" in RULES.md says what follows.
type Moved struct {
	Account, Thread string
	Before, After   rows.Item       // its row before the change, which has read that, and as the change leaves it
	Looked          map[string]bool // the threads that other rules looked at in the same change
	Marked          bool            // whether somebody marked it read or unread in the same change, which then stands
	Timed           bool            // whether somebody set its timer in the same change, which then stands too, unless a rule moves it
	At              time.Time
}

// Run gives the thread's row as these rules of the account leave it, or as it is if its place hasn't changed. A move by one of
// them doesn't run them again. If the code crashes, nothing that they decided counts, and the move stands.
func (m Moved) Run(ctx context.Context, tx *commit.Tx, own ownrules.Lists) (rows.Item, error) {
	if lists.Place(m.After) == lists.Place(m.Before) {
		return m.After, nil
	}
	p := forThread(tx, ownrules.Moved, m.Account, m.Thread, m.Before, m.After, m.Looked, m.At)
	p.marked, p.timed = m.Marked, m.Timed
	p.movedBy = byInRules(lists.PlaceBy(m.After))
	crashed, err := p.run(ctx, own[ownrules.Moved], "")
	if err != nil || crashed {
		return m.After, err
	}
	return p.changed(ctx, m.After)
}

// forThread is for the rules that run for a thread, and not for a message.
func forThread(
	tx *commit.Tx, event, account, id string, before, row rows.Item, looked map[string]bool, at time.Time,
) *placing {
	return &placing{
		delivery: &delivery{Intake: &Intake{account: account, now: func() time.Time { return at }}},
		tx:       tx, event: event, thread: id, before: before, row: row, place: lists.Place(row), had: lists.TimerOf(row), at: at,
		labels: map[string]labelling{}, looked: looked,
	}
}

// changed gives the thread's row with all that the rules for a thread decided.
func (p *placing) changed(ctx context.Context, thread rows.Item) (rows.Item, error) {
	thread, err := p.withLabels(ctx, p.moved(thread))
	switch {
	case err != nil || p.unread == nil:
		return thread, err
	case *p.unread:
		thread, _, err = unread.MarkLast(ctx, p.tx, p.account, thread)
		return thread, err
	}
	thread = maps.Clone(thread)
	unread.Numbers(nil).Save(thread)
	return thread, nil
}

// PlaceAgainNeeds are the parts of a message's row that the modules of rules need.
var PlaceAgainNeeds = []string{rows.PK, "type", "direction", "sortAt", "title", "participants", participantCountName, "senderVerified", "senderKind", "variables", keptResults}

// envelopeOf gives what those parts have of a message's envelope.
func envelopeOf(message rows.Item) contract.Envelope {
	e := contract.Envelope{
		Direction: contract.Direction(text(message["direction"])), SenderVerified: contract.Verified(text(message["senderVerified"])),
		SenderKind: contract.SenderKind(text(message["senderKind"])), Title: text(message["title"]), Variables: map[string]any{},
	}
	for _, p := range list(message["participants"]) { // the senders are first, so a cut list has them
		one := contract.Participant{Role: contract.Role(text(fields(p)["role"])), Address: addressOf(fields(p)["address"])}
		for _, domain := range list(fields(p)["domains"]) {
			one.Domains = append(one.Domains, text(domain))
		}
		e.Participants = append(e.Participants, one)
	}
	for name, value := range fields(message["variables"]) {
		switch v := value.(type) {
		case *types.AttributeValueMemberBOOL:
			e.Variables[name] = v.Value
		case *types.AttributeValueMemberS:
			e.Variables[name] = v.Value
		case *types.AttributeValueMemberN:
			if n, err := strconv.ParseFloat(v.Value, 64); err == nil {
				e.Variables[name] = n
			}
		}
	}
	return e
}

// runAll runs the account's rules, and core's own after them. It says whether those crashed.
func (p *placing) runAll(ctx context.Context) (crashed bool, err error) {
	if p.hasRules() {
		if _, err := p.run(ctx, p.own[p.event], ""); err != nil {
			return false, err
		}
	}
	return p.run(ctx, rules.After, lists.ByCore)
}

// hasRules says whether the account's own rules run for the message: if it came in, or a person wrote it here. Not for one of the
// account's that its type took in, such as what somebody sent with another program.
func (p *placing) hasRules() bool {
	return p.saved != nil || p.envelope.Direction == contract.DirectionIn
}

// run runs a list of rules. What they decide is by each rule, or by this. If the code crashes, what they had decided
// counts, as a message must be stored whatever is wrong with the rules. An error is one of reading, and the attempt fails.
func (p *placing) run(ctx context.Context, list []rules.Rule, by string) (crashed bool, err error) {
	defer func() {
		if r := recover(); r != nil {
			// Not what r says, as that could have something of the message in it.
			slog.ErrorContext(ctx, "the rules crashed", "kind", fmt.Sprintf("%T", r))
			crashed, err = true, nil
		}
	}()
	trigger, isFor := rules.Values{"message": rules.ID(p.message)}, func([]string, string) bool { return true }
	event, _ := ownrules.EventOf(p.event)
	if p.event != ownrules.Arrives { // and some of what isn't for that event relies on there being a message
		isFor = slices.Contains[[]string]
	}
	if p.event != ownrules.Arrives && p.event != ownrules.Saved {
		trigger = rules.Values{"thread": rules.ID(p.thread)}
	}
	trigger[ownrules.TriggerNow] = p.at
	if p.event == ownrules.Moved {
		trigger["movedBy"] = p.movedBy
	}
	return false, rules.Run(ctx, list, trigger,
		func(_, name string, args rules.Values) (rules.Values, error) {
			module := modules[name]
			if module == nil && p.event == ownrules.Arrives { // so it is that of a type
				return p.ofType(name), nil
			}
			if module == nil || !isFor(event.Modules, name) {
				return nil, rules.ErrUnknown
			}
			return module(p, ctx, args)
		},
		func(rule, name string, args rules.Values) (rules.Values, error) {
			action := actions[name]
			if action == nil || !isFor(event.Actions, name) {
				return nil, rules.ErrUnknown
			}
			if by != "" {
				rule = by
			}
			return action(p, ctx, rule, args)
		})
}

// OfMessage takes the message, and gives what every message has, of whatever type:
//   - incoming, suspect and automatic: true or false. The last two are missing if its type didn't say.
//   - subject: text, which can be empty.
//   - senderKind: what sort of sender it has, as a rule above or its type said, or unknown.
//   - from: the address of the sender, and domains: a list with the domain of that, and those above it that have the same
//     owner. Only if it is sure who the sender is.
//   - claimedFrom and claimedDomains: the same, of the first sender that the message names, whoever sent it.
//   - to: a list of the addresses that it is to, each once, and toCount: how many.
//   - thread: the ID of the one that it is in, once it is in one.
//   - wantedThread: the ID of the one that it asks for, if a person wrote it and it asks for one. That may be gone.
//
// Domains are missing if the type gave none. So are to and toCount when a move runs the rules again for a message with so many
// participants that its row hasn't all.
func (p *placing) OfMessage(context.Context, rules.Values) (rules.Values, error) {
	values := rules.Values{"incoming": p.envelope.Direction == contract.DirectionIn, "subject": p.envelope.Title,
		"senderKind": string(cmp.Or(p.senderKind, contract.SenderUnknown))}
	for _, name := range []string{contract.VariableSuspect, contract.VariableAutomatic} {
		if yes, ok := p.envelope.Variables[name].(bool); ok {
			values[name] = yes
		}
	}
	if senders := p.senders(); len(senders) > 0 {
		values["claimedFrom"] = senders[0].Address.Value
		if len(senders[0].Domains) > 0 {
			values["claimedDomains"] = listFor(senders[0].Domains)
		}
	}
	if from, sure := p.sender(); sure {
		values["from"], values["domains"] = from.Value, values["claimedDomains"]
	}
	if !p.cut {
		to := p.recipients()
		values["to"], values["toCount"] = listFor(to), float64(len(to))
	}
	if p.thread != "" {
		values["thread"] = rules.ID(p.thread)
	}
	if p.saved != nil && p.saved.WantedThread != "" {
		values["wantedThread"] = rules.ID(p.saved.WantedThread)
	}
	return values, nil
}

// recipients are the addresses that the message is to, each once.
func (p *placing) recipients() []string {
	had, to := map[contract.Address]bool{}, []string{}
	for _, one := range p.envelope.Participants {
		if one.Role != contract.RoleFrom && !had[one.Address] {
			had[one.Address] = true
			to = append(to, one.Address.Value)
		}
	}
	return to
}

// listFor is a list as rules have it.
func listFor(texts []string) []any {
	list := make([]any, len(texts))
	for i, one := range texts {
		list[i] = one
	}
	return list
}

// FindThread takes the message, and gives:
//   - thread: the ID of the best thread for the message, or of a new one.
//   - youWrote: whether the account has written in it.
//   - inSpam: only with a new one, the ID of the thread in spam that the message's keys lead to, if they do.
func (p *placing) FindThread(ctx context.Context, _ rules.Values) (rules.Values, error) {
	if p.found == nil {
		found, err := p.finder.Find(ctx)
		if err != nil {
			return nil, err
		}
		p.found = &found
	}
	if p.found.Thread == "" {
		values := rules.Values{"thread": rules.ID(p.fresh), "youWrote": false}
		if p.found.InSpam != "" {
			values["inSpam"] = rules.ID(p.found.InSpam)
		}
		return values, nil
	}
	row, err := get(ctx, p.tx, rows.ThreadKey(p.account, p.found.Thread))
	if err != nil {
		return nil, err
	}
	return rules.Values{"thread": rules.ID(p.found.Thread), "youWrote": row[youWrote] != nil}, nil
}

// mayLook says whether the rules can look at a thread, and notes it if so. One that they looked at first, and that the message
// then joined or its keys led to, no longer counts.
func (p *placing) mayLook(thread string) bool {
	if p.looked[thread] || p.isFree(thread) {
		return true
	}
	others := 0
	for looked := range p.looked {
		if !p.isFree(looked) {
			others++
		}
	}
	if others >= maxLooks {
		return false
	}
	p.looked[thread] = true
	return true
}

// isFree says whether a thread doesn't count towards maxLooks.
func (p *placing) isFree(thread string) bool {
	return thread == p.thread || thread == p.fresh || p.found != nil && (thread == p.found.Thread || thread == p.found.InSpam)
}

// OfThread takes a thread, and gives how it is, as the rules so far have left it. A thread that isn't there has none of these,
// and nor has one too many to look at:
//   - id: its ID, to compare with that of a thread that somebody picked.
//   - place: the ID of its place, once it has one.
//   - labels: a list of the IDs of its other labels, which can be empty.
//   - hasUnread: whether anything in it is unread, this message aside. When a move runs the rules again for messages that
//     somebody hadn't seen, those count too, so that a rule that looks at this doesn't hide them.
//   - onlyFrom: who all its mail is from, if that is sure and one address, this message aside.
//   - timer: true if it has a timer, and missing otherwise. OfTimer gives what that is.
func (p *placing) OfThread(ctx context.Context, args rules.Values) (rules.Values, error) {
	thread := idOf(args["thread"])
	if !p.mayLook(thread) {
		slog.InfoContext(ctx, "the rules can't look at another thread, as they have looked at too many", "message", p.message, "thread", thread)
		return nil, nil
	}
	row, err := p.rowOf(ctx, thread)
	if err != nil {
		return nil, err
	}
	values, place := rules.Values{}, lists.Place(row)
	if thread == p.thread {
		place = p.place
	}
	if place != "" {
		values["place"] = rules.ID(place)
	}
	if p.timerOf(thread, row) != nil {
		values["timer"] = true
	}
	if row != nil || thread == p.fresh {
		values["id"] = rules.ID(thread)
		on := []any{}
		if thread == p.thread {
			row = p.labelled(row) // as a rule sees it, even if the thread ends up in spam
		}
		for _, label := range lists.Others(row) {
			on = append(on, rules.ID(label))
		}
		values["labels"], values["hasUnread"] = on, unread.Of(row) != nil
		if thread == p.thread && p.unread != nil {
			values["hasUnread"] = *p.unread && unread.LastIn(row) != nil
		}
	}
	// A rule compares only the text, and not its capitals. So an address that would only look the same as the message's sender
	// isn't given.
	from, _ := p.sender()
	only := addressOf(row[onlyFrom])
	misleads := only.Kind != from.Kind || only.Value != from.Value && strings.EqualFold(only.Value, from.Value)
	if row[onlyFrom] != nil && (p.event != ownrules.Arrives || !misleads) {
		values["onlyFrom"] = only.Value
	}
	return values, nil
}

// OfTimer takes a thread, and gives what its timer has, as the rules so far have left it. A thread with no timer has none of
// these, and nor has one too many to look at:
//   - at: when it comes, or came.
//   - by: who set it, as movedBy has it.
//   - and each value that whoever set it gave it, under the name that it has there.
//
// When time comes, this is the timer that came, whatever the rules have done since. Otherwise a thread has none once a rule
// moved it, unless a rule set one.
func (p *placing) OfTimer(ctx context.Context, args rules.Values) (rules.Values, error) {
	thread := idOf(args["thread"])
	if !p.mayLook(thread) {
		slog.InfoContext(ctx, "the rules can't look at another thread's timer, as they have looked at too many", "message", p.message, "thread", thread)
		return nil, nil
	}
	row, err := p.rowOf(ctx, thread)
	if err != nil {
		return nil, err
	}
	timer := p.timerOf(thread, row)
	if timer == nil {
		return nil, nil
	}
	values := rules.Values{}
	maps.Copy(values, timer.Values)
	values["at"], values["by"] = timer.At, byInRules(timer.By)
	return values, nil
}

// timerOf gives the timer of a thread with this row, as the rules so far have left it, or nil.
func (p *placing) timerOf(thread string, row rows.Item) *lists.Timer {
	switch {
	case thread != p.thread || thread == "":
		return lists.TimerOf(row)
	case p.timer != nil && p.event != ownrules.TimeComes:
		return p.timer
	}
	return p.had
}

// byInRules is how rules have who did something: you, core, or the ID of a rule after rule:.
func byInRules(by string) string {
	if by == lists.ByYou || by == lists.ByCore {
		return by
	}
	return "rule:" + by
}

// rowOf gives the row of a thread, as it was before the rules that run now.
func (p *placing) rowOf(ctx context.Context, thread string) (rows.Item, error) {
	if p.row != nil && thread == p.thread {
		return p.row, nil
	}
	return get(ctx, p.tx, rows.ThreadKey(p.account, thread))
}

// join takes message and thread, which can be the ID new. It puts the message in a thread, if it is in none yet. It gives
// thread, the one that it is in. If the thread isn't there, it does nothing, and a rule below can choose.
func (p *placing) join(ctx context.Context, by string, args rules.Values) (rules.Values, error) {
	if thread := idOf(args["thread"]); p.thread == "" {
		if thread == ownrules.NewThread {
			thread = p.fresh
		}
		row, err := p.toJoin(ctx, thread)
		if err != nil {
			return nil, err
		}
		if thread != p.fresh && row == nil {
			return nil, nil
		}
		p.thread, p.place, p.had, p.threadBy = thread, lists.Place(row), lists.TimerOf(row), by
	}
	return rules.Values{"thread": rules.ID(p.thread)}, nil
}

// toJoin gives the row of a thread that the message may join, or nothing. No rule can make a message join one that core doesn't
// let it. The change relies only on a thread that it can join. If not, a hundred rules that name threads that are gone would
// leave no room for the message.
func (p *placing) toJoin(ctx context.Context, thread string) (rows.Item, error) {
	key := rows.ThreadKey(p.account, thread)
	if err := p.tx.Fetch(ctx, []rows.Item{key}); err != nil || !p.finder.MayJoin(p.tx.Fetched(key)) {
		return nil, err
	}
	row, err := get(ctx, p.tx, key)
	if err != nil || !p.finder.MayJoin(row) { // a rule may have looked at it before it was there
		return nil, err
	}
	return row, nil
}

// move takes thread and place. It puts the thread that the rules run for in the place, unless a rule above chose one. In
// another place it hasn't the timer that it had.
func (p *placing) move(_ context.Context, by string, args rules.Values) (rules.Values, error) {
	place := idOf(args["place"])
	if p.placeBy == "" && p.thread != "" && idOf(args["thread"]) == p.thread && labels.IsPlace(place) {
		if place != p.place && p.event != ownrules.TimeComes {
			p.had = nil
		}
		p.place, p.placeBy = place, by
	}
	return nil, nil
}

// set takes message, and at least one of these. It sets each of them that no rule above did, or none if anything is wrong.
//   - read: true or false.
//   - senderKind: one of those that there are.
//   - about: what a module gave.
func (p *placing) set(_ context.Context, by string, args rules.Values) (rules.Values, error) {
	read, hasRead := args["read"].(bool)
	kind, hasKind := args["senderKind"].(string)
	about, hasAbout := args["about"].(contract.About)
	wrong := args["read"] != nil && !hasRead || args["senderKind"] != nil && !slices.Contains(registered.SenderKinds, kind) ||
		args["about"] != nil && !hasAbout
	if wrong || !hasRead && !hasKind && !hasAbout {
		return nil, rules.ErrUnknown
	}
	if idOf(args["message"]) != p.message || p.again { // of one that is there, only its thread's place is to be decided
		return nil, nil
	}
	if hasRead && p.readBy == "" {
		p.read, p.readBy = read, by
	}
	if hasKind && p.senderKindBy == "" {
		p.senderKind, p.senderKindBy = contract.SenderKind(kind), by
	}
	if hasAbout && p.about == nil {
		p.about = &about
	}
	return nil, nil
}

// setThread takes thread, and read: true or false. It marks the whole thread read, or its last message that came in unread,
// unless a rule above or a person in the same change marked it.
func (p *placing) setThread(_ context.Context, _ string, args rules.Values) (rules.Values, error) {
	read, ok := args["read"].(bool)
	if !ok {
		return nil, rules.ErrUnknown
	}
	if idOf(args["thread"]) == p.thread && p.unread == nil && !p.marked {
		p.unread = new(!read)
	}
	return nil, nil
}

// setTimer takes thread, and at: a moment. Any other argument is a value for the timer to keep, under its own name. It gives
// the thread that the rules run for a timer, unless a rule above or a person in the same change did. A move in the same run
// doesn't clear it, whichever came first. If the timer can't be, as it is too far ahead or has too much in it, a rule below can
// set one.
func (p *placing) setTimer(ctx context.Context, by string, args rules.Values) (rules.Values, error) {
	at, ok := args["at"].(time.Time)
	if !ok {
		return nil, rules.ErrUnknown
	}
	if p.timer != nil || p.timed || p.thread == "" || idOf(args["thread"]) != p.thread {
		return nil, nil
	}
	values := maps.Clone(args)
	delete(values, "thread")
	delete(values, "at")
	timer, ok := lists.NewTimer(at, by, values, p.now())
	if !ok {
		slog.InfoContext(ctx, "a rule can't set a timer that is so far ahead, or that has this in it", "rule", by, "thread", p.thread)
		return nil, nil
	}
	p.timer = timer
	return nil, nil
}

// labelling is what the first rule that named a label decided about it.
type labelling struct {
	by      string
	on      bool
	nothing bool // it can't be done, or changes nothing
}

// putOn takes thread and label, the ID of one of the account's own, or of one of core's that a person can put on. It puts the
// label on the message's thread, unless a rule above decided about that label, or somebody took it off by hand.
func (p *placing) putOn(ctx context.Context, by string, args rules.Values) (rules.Values, error) {
	return p.label(ctx, true, by, args)
}

// takeOff takes thread and label, as putOn does. It takes the label off the message's thread, unless a rule above decided
// about that label, or somebody put it on by hand.
func (p *placing) takeOff(ctx context.Context, by string, args rules.Values) (rules.Values, error) {
	return p.label(ctx, false, by, args)
}

func (p *placing) label(ctx context.Context, on bool, by string, args rules.Values) (rules.Values, error) {
	label := idOf(args["label"])
	if label == "" {
		return nil, rules.ErrUnknown
	}
	if _, decided := p.labels[label]; decided || p.again || p.thread == "" || idOf(args["thread"]) != p.thread {
		return nil, nil
	}
	thread, err := p.rowOf(ctx, p.thread)
	if err != nil {
		return nil, err
	}
	why := ""
	if on {
		if why, err = p.whyNot(ctx, thread, label); err != nil {
			return nil, err
		}
		if why != "" {
			slog.InfoContext(ctx, "a rule can't put a label on", "rule", by, "label", label, "why", why)
		}
	}
	p.labels[label] = labelling{
		by: by, on: on,
		nothing: why != "" || on == lists.Has(thread, label) || !on && (labels.IsPlace(label) || lists.IsByHand(thread, label)),
	}
	return nil, nil
}

// whyNot says why a rule can't put a label on the thread, or nothing if it can. The row is as it was before these rules.
func (p *placing) whyNot(ctx context.Context, thread rows.Item, label string) (string, error) {
	switch {
	case lists.Has(thread, label): // it is on already, or is its place
		return "", nil
	case lists.IsTakenOff(thread, label):
		return "somebody took it off", nil
	case labels.Is(label):
		if !labels.IsByHand(label) {
			return "only core puts it on", nil
		}
		return "", nil
	case !ownlabels.IsID(label):
		return "there is no such label", nil
	}
	// One that the same change takes off still counts. Each label that was there or will be takes room in the transaction, and
	// "Commits" in DATA-MODEL.md has it for this many.
	all := map[string]bool{label: true}
	for _, id := range slices.Concat(lists.Others(thread), lists.Others(p.before)) {
		all[id] = true
	}
	for id, l := range p.labels {
		all[id] = all[id] || l.on && !l.nothing
	}
	maps.DeleteFunc(all, func(id string, takesRoom bool) bool { return !takesRoom || labels.Is(id) })
	if len(all) > lists.MaxOwn {
		return "the thread has too many", nil
	}
	there, err := ownlabels.IsThere(ctx, p.tx, p.account, label)
	if err == nil && !there {
		return "there is no such label", nil
	}
	return "", err
}

// labelled gives a thread's row with what the rules decided about its labels so far.
func (p *placing) labelled(thread rows.Item) rows.Item {
	if thread == nil { // a new one
		thread = rows.Item{}
	}
	for label, l := range p.labels {
		switch {
		case l.nothing:
		case l.on:
			thread = lists.PutOn(thread, label, l.by, p.now().UnixMilli())
		default:
			thread = lists.TakeOff(thread, label, l.by)
		}
	}
	return thread
}

// withLabels gives a thread's row with all that the rules decided about its labels. The labels that it puts on have to be there
// when the change is saved. A thread in spam gets none, as its mail has no say.
func (p *placing) withLabels(ctx context.Context, thread rows.Item) (rows.Item, error) {
	if p.place == labels.Spam {
		return thread, nil
	}
	for label, l := range p.labels {
		if l.on && !l.nothing && !labels.Is(label) {
			if err := ownlabels.MustBeThere(ctx, p.tx, p.account, label); err != nil {
				return nil, err
			}
		}
	}
	return p.labelled(thread), nil
}

func idOf(value any) string {
	id, _ := value.(rules.ID)
	return string(id)
}
