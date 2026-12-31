package intake

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"strings"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/labels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownrules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threading"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// newThread is, in a rule, a thread that isn't there yet.
const newThread = "new"

// placing is what the rules have decided so far about where a new message goes, in one attempt at the transaction.
type placing struct {
	*delivery
	tx     *commit.Tx
	finder *threading.Finder
	own    []rules.Rule // the account's rules, for a message that came in
	fresh  string       // the ID of a new thread, if the message starts one

	found  *threading.Found // where the message's keys lead, once a rule asked
	thread string           // the one that the message is in, once a rule joined it to one
	place  string           // the one that its thread is in, once it has one
	// The rules that decided, or core.
	threadBy, placeBy string
	read              bool // whether the message is
	cut               bool // whether the message has more participants than the envelope here does
	readBy            string
}

// modules are what a rule can run, and actions what it can do. "Built-in modules" in MODULES.md and "Actions" in RULES.md
// describe them. All of these need all their arguments, so the engine has checked that those that the rule has are there.
// The comment on each says which arguments it takes, and which values it gives.
var (
	modules = map[string]func(*placing, context.Context, rules.Values) (rules.Values, error){
		"message": (*placing).ofMessage, "findThread": (*placing).findThread, "thread": (*placing).ofThread,
	}
	actions = map[string]func(p *placing, ctx context.Context, by string, args rules.Values) (rules.Values, error){
		"joinThread": (*placing).join, "moveThread": (*placing).move, "setMessage": (*placing).set,
	}
)

// placed runs the rules. Whatever they do, the message has a thread after it, and that a place.
func (d *delivery) placed(ctx context.Context, tx *commit.Tx, finder *threading.Finder) (*placing, error) {
	own := d.envelope.Direction == contract.DirectionOut
	p := &placing{delivery: d, tx: tx, finder: finder, fresh: strings.ToLower(rand.Text()), read: own}
	if !own { // the rules for one of the account's own come in step 11.7
		var err error
		if p.own, err = ownrules.Running(ctx, tx, d.dynamo, d.table, d.account, ownrules.Arrives); err != nil {
			return nil, err
		}
	}
	crashed, err := p.runAll(ctx)
	if err != nil {
		return nil, err
	}
	if crashed {
		p.read = own
	}
	if crashed || p.thread == "" || p.place == "" {
		p.thread, p.threadBy = p.fresh, lists.ByCore
		p.place, p.placeBy = labels.Inbox, lists.ByCore
	}
	return p, nil
}

// PlaceAgain gives a thread's row with the thread where these messages take it, as though they had come in just now, in
// this order, by these rules of the account. Somebody moved the thread, and hadn't seen them. "Moving a thread that has just
// changed" in ORGANISING.md says why. The rules decide only about its place, and the change must have read the thread's row.
// The messages are the parts of their rows in PlaceAgainNeeds.
func PlaceAgain(
	ctx context.Context, tx *commit.Tx, own []rules.Rule, account, id string, thread rows.Item, messages []rows.Item, at int64,
) (rows.Item, error) {
	for _, message := range messages {
		d := &delivery{
			Intake: &Intake{account: account}, message: strings.TrimPrefix(text(message[rows.PK]), rows.MessagePartition(account, "")),
			envelope: envelopeOf(message),
		}
		was := lists.Place(thread)
		p := &placing{delivery: d, tx: tx, own: own, found: &threading.Found{Thread: id}, thread: id, place: was,
			cut: int64(len(list(message["participants"]))) < numberOf(message[participantCountName])}
		crashed, err := p.runAll(ctx)
		if err != nil {
			return nil, err
		}
		if crashed {
			p.place, p.placeBy = labels.Inbox, lists.ByCore
		}
		if p.place != was {
			thread = lists.Move(thread, p.place, p.placeBy, at)
		}
	}
	return thread, nil
}

// PlaceAgainNeeds are the parts of a message's row that the modules of rules need.
var PlaceAgainNeeds = []string{rows.PK, "direction", "title", "participants", participantCountName, "senderVerified", "variables"}

// envelopeOf gives what those parts have of a message's envelope.
func envelopeOf(message rows.Item) contract.Envelope {
	e := contract.Envelope{
		Direction: contract.Direction(text(message["direction"])), SenderVerified: contract.Verified(text(message["senderVerified"])),
		Title: text(message["title"]), Variables: map[string]any{},
	}
	for _, p := range list(message["participants"]) { // the senders are first, so a cut list has them
		one := contract.Participant{Role: contract.Role(text(fields(p)["role"])), Address: addressOf(fields(p)["address"])}
		for _, domain := range list(fields(p)["domains"]) {
			one.Domains = append(one.Domains, text(domain))
		}
		e.Participants = append(e.Participants, one)
	}
	for name, value := range fields(message["variables"]) {
		if yes, ok := value.(*types.AttributeValueMemberBOOL); ok { // no module gives any other yet
			e.Variables[name] = yes.Value
		}
	}
	return e
}

// runAll runs the account's rules, and core's own after them. It says whether those crashed.
func (p *placing) runAll(ctx context.Context) (crashed bool, err error) {
	if p.envelope.Direction == contract.DirectionIn {
		if _, err := p.run(ctx, p.own, ""); err != nil {
			return false, err
		}
	}
	return p.run(ctx, rules.After, lists.ByCore)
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
	return false, rules.Run(ctx, list, rules.Values{"message": rules.ID(p.message)},
		func(_, name string, args rules.Values) (rules.Values, error) {
			module := modules[name]
			if module == nil {
				return nil, rules.ErrUnknown
			}
			return module(p, ctx, args)
		},
		func(rule, name string, args rules.Values) (rules.Values, error) {
			action := actions[name]
			if action == nil {
				return nil, rules.ErrUnknown
			}
			if by != "" {
				rule = by
			}
			return action(p, ctx, rule, args)
		})
}

// ofMessage takes the message, and gives what every message has, of whatever type:
//   - incoming, suspect and automatic: true or false. The last two are missing if its type didn't say.
//   - subject: text, which can be empty.
//   - from: the address of the sender, and domains: a list with the domain of that, and those above it that have the same
//     owner. Only if it is sure who the sender is.
//   - claimedFrom and claimedDomains: the same, of the first sender that the message names, whoever sent it.
//   - to: a list of the addresses that it is to, each once, and toCount: how many.
//   - thread: the ID of the one that it is in, once it is in one.
//
// Domains are missing if the type gave none. So are to and toCount when a move runs the rules again for a message with so many
// participants that its row hasn't all.
func (p *placing) ofMessage(context.Context, rules.Values) (rules.Values, error) {
	values := rules.Values{"incoming": p.envelope.Direction == contract.DirectionIn, "subject": p.envelope.Title}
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

// findThread takes the message, and gives:
//   - thread: the ID of the best thread for the message, or of a new one.
//   - youWrote: whether the account has written in it.
//   - inSpam: only with a new one, the ID of the thread in spam that the message's keys lead to, if they do.
func (p *placing) findThread(ctx context.Context, _ rules.Values) (rules.Values, error) {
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

// ofThread takes a thread, and gives how it is, as the rules so far have left it. A thread that isn't there has none of these:
//   - place: the ID of its place, once it has one.
//   - labels: a list of the IDs of its other labels, which can be empty.
//   - hasUnread: whether anything in it is unread, this message aside. When a move runs the rules again for messages that
//     somebody hadn't seen, those count too, so that a rule that looks at this doesn't hide them.
//   - onlyFrom: who all its mail is from, if that is sure and one address, this message aside.
func (p *placing) ofThread(ctx context.Context, args rules.Values) (rules.Values, error) {
	thread := idOf(args["thread"])
	row, err := get(ctx, p.tx, rows.ThreadKey(p.account, thread))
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
	if row != nil || thread == p.fresh {
		on := []any{}
		for _, label := range lists.Others(row) {
			on = append(on, rules.ID(label))
		}
		unread, _ := row["unread"].(*types.AttributeValueMemberBOOL)
		values["labels"], values["hasUnread"] = on, unread != nil && unread.Value
	}
	// A rule compares only the text, and not its capitals. So an address that would only look the same isn't given.
	from, _ := p.sender()
	only := addressOf(row[onlyFrom])
	if row[onlyFrom] != nil && only.Kind == from.Kind && (only.Value == from.Value || !strings.EqualFold(only.Value, from.Value)) {
		values["onlyFrom"] = only.Value
	}
	return values, nil
}

// join takes message and thread, which can be the ID new. It puts the message in a thread, if it is in none yet. It gives
// thread, the one that it is in.
func (p *placing) join(ctx context.Context, by string, args rules.Values) (rules.Values, error) {
	if thread := idOf(args["thread"]); p.thread == "" {
		if thread == newThread {
			thread = p.fresh
		}
		row, err := get(ctx, p.tx, rows.ThreadKey(p.account, thread))
		if err != nil {
			return nil, err
		}
		// No rule can make a message join one that core doesn't let it.
		if thread != p.fresh && !p.finder.MayJoin(row) {
			return nil, nil
		}
		p.thread, p.place, p.threadBy = thread, lists.Place(row), by
	}
	return rules.Values{"thread": rules.ID(p.thread)}, nil
}

// move takes thread and place. It puts the message's thread in the place, unless a rule above chose one.
func (p *placing) move(_ context.Context, by string, args rules.Values) (rules.Values, error) {
	place := idOf(args["place"])
	if p.placeBy == "" && p.thread != "" && idOf(args["thread"]) == p.thread && labels.IsPlace(place) {
		p.place, p.placeBy = place, by
	}
	return nil, nil
}

// set takes message and read, which is true or false. It marks the message read or unread, unless a rule above did. Later
// steps add other fields.
func (p *placing) set(_ context.Context, by string, args rules.Values) (rules.Values, error) {
	read, ok := args["read"].(bool)
	if !ok {
		return nil, rules.ErrUnknown
	}
	if p.readBy == "" && idOf(args["message"]) == p.message {
		p.read, p.readBy = read, by
	}
	return nil, nil
}

func idOf(value any) string {
	id, _ := value.(rules.ID)
	return string(id)
}
