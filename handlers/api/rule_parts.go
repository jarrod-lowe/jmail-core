package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/modules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/modules/manifest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownrules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/words"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
)

// rulePartsVersion changes whenever anything that a rule can be made of does, or its name in any language, and otherwise stays
// the same. So a release that changes nothing of it leaves the copies that clients keep as they are. These are the types of
// message that registered.
func (h *Handler) rulePartsVersion(manifests []contract.Manifest) (api.RulePartsStamp, error) {
	own, err := ownrules.Phrases()
	if err != nil {
		return "", err
	}
	all := map[string]api.RuleParts{}
	having := []words.Phrases{h.core, own}
	for _, m := range manifests {
		if _, ok := modules.OfType(m); ok {
			having = append(having, m.Words)
		}
	}
	for _, phrases := range having {
		for language := range phrases {
			if all[language], err = h.ruleParts(language, manifests); err != nil {
				return "", err
			}
		}
	}
	data, err := json.Marshal(all, json.Deterministic(true))
	if err != nil {
		return "", errors.New("what a rule can be made of can't be written as JSON")
	}
	sum := sha256.Sum256(data)
	return api.RulePartsStamp(hex.EncodeToString(sum[:8])), nil // enough to tell a few versions apart
}

// ruleParts are the lists of the package ownrules, which checks rules with them, with the names in one language, and the same of these
// types of message. It leaves out the language and the version.
func (h *Handler) ruleParts(language string, manifests []contract.Manifest) (api.RuleParts, error) {
	phrases, err := ownrules.Phrases()
	if err != nil {
		return api.RuleParts{}, err
	}
	n := namer{rules: words.In(phrases, language), core: words.In(h.core, language)}
	for _, m := range manifests {
		if _, ok := modules.OfType(m); ok { // otherwise the name could be that of a module of core's
			n.add(m, words.In(m.Words, language))
		}
	}
	allModules, events := ownrules.PartsWith(manifests)
	parts := api.RuleParts{
		Trigger: n.part(ownrules.Trigger, ownrules.Trigger), Modules: n.does("module.", allModules), Actions: n.does("action.", ownrules.Actions),
		Limits: api.RuleLimits{Steps: ownrules.MaxSteps, Values: ownrules.MaxValues, Text: ownrules.MaxText, Bytes: ownrules.MaxBytes},
	}
	for _, form := range ownrules.StepForms {
		parts.Steps = append(parts.Steps, n.part(form, "step."+form))
	}
	for _, e := range events {
		key := "event." + e.When
		parts.Events = append(parts.Events, api.RuleEvent{
			Id: api.RuleTrigger(e.When), Name: n.name(key), About: n.about(key), Gives: n.values(key, e.Gives), Modules: e.Modules, Actions: e.Actions,
		})
	}
	for _, c := range ownrules.Comparisons {
		parts.Comparisons = append(parts.Comparisons, api.RuleComparison{
			Id: api.RuleComparisonName(c.Name), Name: n.name("comparison." + c.Name), TakesValues: c.TakesValues,
		})
	}
	for _, k := range ownrules.Kinds {
		kind := api.RuleKind{Kind: api.RuleKindName(k.Kind), Compare: as[api.RuleComparisonName](k.Compare), Written: n.written(k), Refs: as[api.RuleKindName](k.Refs)}
		if k.ListOf != "" {
			kind.ListOf = new(api.RuleKindName(k.ListOf))
		}
		parts.Kinds = append(parts.Kinds, kind)
	}
	return parts, nil
}

// as is a list of texts of one type as a list of another, and never nil.
func as[To, From ~string](list []From) []To {
	found := make([]To, len(list))
	for i, one := range list {
		found[i] = To(one)
	}
	return found
}

// namer has the phrases of one language. Those of the rules are in parts.json, and core's own have the names of its labels.
// TestEverythingHasAPhrase in the package ownrules has the same keys.
type namer struct{ rules, core map[string]string }

// add has the phrases of a type of message too, under the keys that a module's are found by.
func (n namer) add(m contract.Manifest, phrases map[string]string) {
	module := "module." + m.Type
	n.rules["name."+module], n.rules["about."+module] = phrases[contract.PhraseName], phrases[contract.PhraseAbout]
	for _, v := range m.Variables {
		key := module + ".gives." + v.Key
		n.rules["name."+key], n.rules["about."+key] = phrases[contract.PhraseVariable(v.Key)], phrases[contract.PhraseAboutVariable(v.Key)]
		for _, value := range v.Values {
			n.rules["name."+key+"."+value] = phrases[contract.PhraseValue(v.Key, value)]
		}
	}
}

func (n namer) name(key string) api.RulePhrase  { return api.RulePhrase(n.rules["name."+key]) }
func (n namer) about(key string) api.RulePhrase { return api.RulePhrase(n.rules["about."+key]) }

func (n namer) part(id, key string) api.RulePartName {
	return api.RulePartName{Id: id, Name: n.name(key)}
}

func (n namer) does(what string, all []ownrules.Does) []api.RulePart {
	parts := make([]api.RulePart, len(all))
	for i, d := range all {
		key := what + d.Name
		parts[i] = api.RulePart{
			Id: d.Name, Name: n.name(key), About: n.about(key), Takes: make([]api.RuleArgument, len(d.Takes)), NeedsAny: d.NeedsAny, Gives: n.values(key, d.Gives),
		}
		if d.TakesOwn > 0 {
			parts[i].TakesOwn = &api.RuleOwnArguments{Kind: api.RuleKindName(ownrules.AValue), Most: int64(d.TakesOwn), NotNamed: ownrules.ReservedNames}
		}
		if d.GivesOwn {
			parts[i].GivesOwn = new(api.RuleKindName(ownrules.AValue))
		}
		for j, a := range d.Takes {
			argument := "argument." + a.Key
			parts[i].Takes[j] = api.RuleArgument{
				Key: a.Key, Name: n.name(argument), Kind: api.RuleKindName(a.Kind), Values: n.choices(argument, a.Values), Needed: a.Needed,
			}
		}
	}
	return parts
}

func (n namer) values(from string, given []manifest.Variable) []api.RuleValue {
	values := make([]api.RuleValue, len(given))
	for i, v := range given {
		key := from + ".gives." + v.Key
		values[i] = api.RuleValue{Key: v.Key, Name: n.name(key), About: n.about(key), Kind: api.RuleKindName(v.Kind), Values: n.choices(key, v.Values)}
	}
	return values
}

func (n namer) choices(of string, values []string) api.RuleChoices {
	var choices api.RuleChoices
	for _, value := range values {
		choices = append(choices, api.RuleChoice{Value: value, Name: n.name(of + "." + value)})
	}
	return choices
}

func (n namer) written(k ownrules.Kind) *api.RuleWritten {
	if k.Written == "" {
		return nil
	}
	written := &api.RuleWritten{As: string(k.Written), Of: unlessEmpty(string(k.Of))}
	if k.Written == ownrules.FormYesNo || k.Written == ownrules.FormAny {
		written.Yes, written.No = new(n.name("yes")), new(n.name("no"))
	}
	if k.IDs != nil {
		for _, id := range k.IDs() {
			one := api.RulePartName{Id: id, Name: api.RulePhrase(n.core["label."+id])}
			if id == ownrules.NewThread {
				one = n.part(id, "thread."+id)
			}
			written.Ids = append(written.Ids, one)
		}
	}
	return written
}
