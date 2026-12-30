package intake

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"strings"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/labels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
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
	fresh  string // the ID of a new thread, if the message starts one

	found, other string // where the message's keys lead, once a rule asked
	thread       string // the one that the message is in, once a rule joined it to one
	place        string // the one that its thread is in, once it has one
	// The rules that decided, or core.
	threadBy, placeBy string
}

// modules are what a rule can run, and actions what it can do. "Built-in modules" in MODULES.md and "Actions" in RULES.md
// describe them. All of these need all their arguments, so the engine has checked that those that the rule has are there.
var (
	modules = map[string]func(*placing, context.Context, rules.Values) (rules.Values, error){
		"message": (*placing).ofMessage, "findThread": (*placing).findThread, "thread": (*placing).ofThread,
	}
	actions = map[string]func(p *placing, ctx context.Context, by string, args rules.Values) (rules.Values, error){
		"joinThread": (*placing).join, "moveThread": (*placing).move,
	}
)

// placed runs the rules. Whatever they do, the message has a thread after it, and that a place.
func (d *delivery) placed(ctx context.Context, tx *commit.Tx, finder *threading.Finder) (*placing, error) {
	p := &placing{delivery: d, tx: tx, finder: finder, fresh: strings.ToLower(rand.Text())}
	if d.envelope.Direction == contract.DirectionIn { // the rules for one of the account's own come in step 11.7
		if _, err := p.run(ctx, rules.Starting, ""); err != nil {
			return nil, err
		}
	}
	crashed, err := p.run(ctx, rules.After, lists.ByCore)
	if err != nil {
		return nil, err
	}
	if crashed || p.thread == "" || p.place == "" {
		p.thread, p.threadBy = p.fresh, lists.ByCore
		p.place, p.placeBy = labels.Inbox, lists.ByCore
	}
	return p, nil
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

// ofMessage gives what every message has, of whatever type.
func (p *placing) ofMessage(context.Context, rules.Values) (rules.Values, error) {
	values := rules.Values{}
	for _, name := range []string{contract.VariableSuspect, contract.VariableAutomatic} {
		if yes, ok := p.envelope.Variables[name].(bool); ok {
			values[name] = yes
		}
	}
	if p.thread != "" {
		values["thread"] = rules.ID(p.thread)
	}
	return values, nil
}

// findThread gives the best thread for the message, or a new one, and whether the account has written in it.
func (p *placing) findThread(ctx context.Context, _ rules.Values) (rules.Values, error) {
	if p.found == "" {
		var err error
		if p.found, p.other, err = p.finder.Find(ctx); err != nil {
			return nil, err
		}
		if p.found == "" {
			p.found = p.fresh
		}
	}
	row, err := get(ctx, p.tx, rows.ThreadKey(p.account, p.found))
	if err != nil {
		return nil, err
	}
	return rules.Values{"thread": rules.ID(p.found), "youWrote": row[youWrote] != nil}, nil
}

// ofThread gives how a thread is, as the rules so far have left it. A new one has no place.
func (p *placing) ofThread(ctx context.Context, args rules.Values) (rules.Values, error) {
	place := p.place
	if thread := idOf(args["thread"]); thread != p.thread {
		row, err := get(ctx, p.tx, rows.ThreadKey(p.account, thread))
		if err != nil {
			return nil, err
		}
		place = lists.Place(row)
	}
	if place == "" {
		return nil, nil
	}
	return rules.Values{"place": rules.ID(place)}, nil
}

// join puts the message in a thread, if it is in none yet. It gives the one that it is in.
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

// move puts the message's thread in a place, unless a rule above chose one.
func (p *placing) move(_ context.Context, by string, args rules.Values) (rules.Values, error) {
	place := idOf(args["place"])
	if p.placeBy == "" && p.thread != "" && idOf(args["thread"]) == p.thread && labels.IsPlace(place) {
		p.place, p.placeBy = place, by
	}
	return nil, nil
}

func idOf(value any) string {
	id, _ := value.(rules.ID)
	return string(id)
}
