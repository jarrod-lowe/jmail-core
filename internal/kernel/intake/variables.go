package intake

import (
	"context"
	"log/slog"
	"maps"
	"slices"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
)

// This file has what a message's type found out about it. "A message type's own" in MODULES.md describes it.

// known gives those of a message's variables that core keeps: the two that every type has, and those that are as the type's manifest
// says. It logs the names of the others, which the type's own code made up. Their values could be the sender's.
func known(ctx context.Context, of contract.Manifest, message string, sent map[string]any) map[string]any {
	found, dropped := map[string]any{}, []string{}
	for _, name := range slices.Sorted(maps.Keys(sent)) {
		i := slices.IndexFunc(of.Variables, func(v contract.Variable) bool { return v.Key == name })
		if name == contract.VariableSuspect || name == contract.VariableAutomatic || i >= 0 && of.Variables[i].Fits(sent[name]) {
			found[name] = sent[name]
		} else {
			dropped = append(dropped, name)
		}
	}
	if len(dropped) > 0 {
		slog.ErrorContext(ctx, "a type sent variables that aren't as its manifest says, so they are left out",
			"type", of.Type, "message", message, "variables", dropped)
	}
	return found
}

// ofType gives what the module of a type does: the type's own variables of the message. It gives nothing if the message is of
// another type, which is also so for a name that is of none. Saving a rule refuses such a name.
func (p *placing) ofType(name string) rules.Values {
	if name != p.kind {
		return nil
	}
	values := rules.Values(maps.Clone(p.envelope.Variables))
	delete(values, contract.VariableSuspect) // these two are the message module's
	delete(values, contract.VariableAutomatic)
	return values
}
