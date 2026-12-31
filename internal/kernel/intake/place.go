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
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownlabels"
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
	labels            map[string]labelling
	again             bool // whether the message was there, and only its thread's place is to be decided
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
		"labelThread": (*placing).putOn, "unlabelThread": (*placing).takeOff,
	}
)

// placed runs the rules. Whatever they do, the message has a thread after it, and that a place.
func (d *delivery) placed(ctx context.Context, tx *commit.Tx, finder *threading.Finder) (*placing, error) {
	own := d.envelope.Direction == contract.DirectionOut
	p := &placing{delivery: d, tx: tx, finder: finder, fresh: strings.ToLower(rand.Text()), read: own, labels: map[string]labelling{}}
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
		p.labels = nil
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
		p := &placing{delivery: d, tx: tx, own: own, found: &threading.Found{Thread: id}, thread: id, place: was, again: true,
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
		if thread == p.thread {
			row = p.labelled(row) // as a rule sees it, even if the thread ends up in spam
		}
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
	thread, err := get(ctx, p.tx, rows.ThreadKey(p.account, p.thread))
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

// whyNot says why a rule can't put a label on the thread, or nothing if it can. The row is as it was before the message.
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
	// One that a rule takes off for this message still counts. Each label that was there or will be takes room in the
	// transaction, and "Commits" in DATA-MODEL.md has it for this many.
	count := lists.Own(thread)
	for id, l := range p.labels {
		if l.on && !l.nothing && !labels.Is(id) {
			count++
		}
	}
	if count >= lists.MaxOwn {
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
