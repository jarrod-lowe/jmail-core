// Package modules is the registry of modules: every one that a rule can run, with its manifest. The same manifest is used to
// check a rule when it is saved and to run it. "The registry" in MODULES.md describes it.
//
// To add a module, give it a package of its own beside manifest, which needs nothing of core's but that, and an entry in All.
package modules

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/modules/account"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/modules/github"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/modules/manifest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/modules/times"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
)

// Module is one that a rule can run. Run is only called with all the arguments that are Needed, and an error of it is one of
// reading.
type Module struct {
	manifest.Manifest
	Run func(core Core, ctx context.Context, args rules.Values) (rules.Values, error)
	// GivesOwn says whether it also gives values that its manifest doesn't name, as a rule chose their names. Only a module of
	// core's own can.
	GivesOwn bool
}

// Core is what a module can be given of the message or the thread that the rules run for. The package intake has it, as this
// has to read with the change that the rules are for.
type Core interface {
	OfMessage(ctx context.Context, args rules.Values) (rules.Values, error)
	FindThread(ctx context.Context, args rules.Values) (rules.Values, error)
	OfThread(ctx context.Context, args rules.Values) (rules.Values, error)
	OfTimer(ctx context.Context, args rules.Values) (rules.Values, error)
	OfContacts(ctx context.Context, args rules.Values) (rules.Values, error)
	// Once gives what a module makes of the parts of the message that its manifest asks for. It runs only once for a message, and
	// core keeps what it gave.
	Once(ctx context.Context, m manifest.Manifest, read func(manifest.Parts) map[string]any) rules.Values
}

// SenderKinds are the kinds of sender that there are.
var SenderKinds = []string{
	string(contract.SenderPerson), string(contract.SenderOrganisation), string(contract.SenderBulk),
	string(contract.SenderNotification), string(contract.SenderUnknown),
}

// All are the modules that there are. In intake, the comment on each of Core's says what its values mean.
var All = []Module{
	{manifest.Manifest{
		Module: "message", ContractVersion: manifest.Version, Version: 2,
		Args: []manifest.Arg{needs("message", manifest.Message)},
		Variables: []manifest.Variable{
			gives("incoming", manifest.YesNo), gives("suspect", manifest.YesNo), gives("automatic", manifest.YesNo),
			{Key: "senderKind", Type: manifest.Type{Kind: manifest.Choice, Values: SenderKinds}},
			gives("subject", manifest.Text), gives("from", manifest.Text), gives("domains", manifest.Texts),
			gives("claimedFrom", manifest.Text), gives("claimedDomains", manifest.Texts),
			gives("to", manifest.Texts), gives("toCount", manifest.Number), gives("thread", manifest.Thread),
			gives("wantedThread", manifest.Thread),
		},
	}, Core.OfMessage, false},
	{manifest.Manifest{
		Module: "contacts", ContractVersion: manifest.Version, Version: 1,
		Args: []manifest.Arg{needs("address", manifest.AddressOrList)},
		Variables: []manifest.Variable{
			gives("id", manifest.Text), gives("count", manifest.Number), gives("labels", manifest.Labels),
		},
	}, Core.OfContacts, false},
	{manifest.Manifest{
		Module: "findThread", ContractVersion: manifest.Version, Version: 1,
		Args: []manifest.Arg{needs("message", manifest.Message)},
		Variables: []manifest.Variable{
			gives("thread", manifest.Thread), gives("inSpam", manifest.Thread), gives("youWrote", manifest.YesNo),
		},
	}, Core.FindThread, false},
	{manifest.Manifest{
		Module: "thread", ContractVersion: manifest.Version, Version: 2,
		Args: []manifest.Arg{needs("thread", manifest.Thread)},
		Variables: []manifest.Variable{
			gives("id", manifest.Thread), gives("place", manifest.Place), gives("labels", manifest.Labels),
			gives("hasUnread", manifest.YesNo), gives("onlyFrom", manifest.Text), gives("timer", manifest.YesNo),
		},
	}, Core.OfThread, false},
	{manifest.Manifest{
		Module: "timer", ContractVersion: manifest.Version, Version: 1,
		Args:      []manifest.Arg{needs("thread", manifest.Thread)},
		Variables: []manifest.Variable{gives("at", manifest.Moment), gives("by", manifest.Text)},
	}, Core.OfTimer, true},
	alone(times.Manifest, times.Read),
	alone(account.Manifest, account.Read),
	once(github.Manifest, github.Read),
}

// IsTaken says whether no type of message can have this name, as one is also the name of its module.
func IsTaken(name string) bool {
	return manifest.IsReserved(name) || slices.ContainsFunc(All, func(m Module) bool { return m.Module == name })
}

// OfType is the module of a type of message: what a rule can find out of a message from the type's own variables, which came with
// it. It isn't ok if the type has none, or if core has taken its name since it registered.
func OfType(m contract.Manifest) (manifest.Manifest, bool) {
	if len(m.Variables) == 0 || IsTaken(m.Type) {
		return manifest.Manifest{}, false
	}
	of := manifest.Manifest{
		Module: m.Type, ContractVersion: manifest.Version, Version: 1, Args: []manifest.Arg{needs("message", manifest.Message)},
	}
	for _, v := range m.Variables {
		if kind, known := kindOf[v.Kind]; known {
			of.Variables = append(of.Variables, manifest.Variable{Key: v.Key, Type: manifest.Type{Kind: kind, Values: v.Values}})
		}
	}
	return of, true
}

// kindOf has the kinds that a type's variables can have.
var kindOf = map[contract.VariableKind]manifest.Kind{
	contract.KindText: manifest.Text, contract.KindChoice: manifest.Choice, contract.KindYesNo: manifest.YesNo, contract.KindNumber: manifest.Number,
}

// once is a module that needs only some parts of the message.
func once(m manifest.Manifest, read func(manifest.Parts) map[string]any) Module {
	return Module{m, func(core Core, ctx context.Context, _ rules.Values) (rules.Values, error) {
		return core.Once(ctx, m, read), nil
	}, false}
}

// alone is a module that needs nothing but its arguments.
func alone(m manifest.Manifest, read func(args map[string]any) map[string]any) Module {
	return Module{m, func(_ Core, _ context.Context, args rules.Values) (rules.Values, error) { return read(args), nil }, false}
}

func needs(key string, kind manifest.Kind) manifest.Arg {
	return manifest.Arg{Key: key, Type: manifest.Type{Kind: kind}, Needed: true}
}

func gives(key string, kind manifest.Kind) manifest.Variable {
	return manifest.Variable{Key: key, Type: manifest.Type{Kind: kind}}
}

// check gives all that is wrong with a list of modules, or nil. A test does this for All, so nothing has to when mail comes.
func check(all []Module) error {
	var found []error
	had := map[string]bool{}
	for _, m := range all {
		if err := m.Check(); err != nil {
			found = append(found, fmt.Errorf("%s: %w", m.Module, err))
		}
		if had[m.Module] {
			found = append(found, fmt.Errorf("%s: two modules have this name", m.Module))
		}
		had[m.Module] = true
		if m.Run == nil {
			found = append(found, fmt.Errorf("%s: it has no code", m.Module))
		}
	}
	return errors.Join(found...)
}
