package intake

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/modules/manifest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// This file runs the modules that work on parts of a message, once for each message, and keeps what they gave. "Keeping results"
// in MODULES.md describes it.

// keptResults is, in the row of a message, what those modules gave: a list with the module, its version and its values.
const keptResults = "modules"

const (
	maxResultBytes = 4_000   // of what one module gave, in the row
	maxPartBytes   = 200_000 // of a message's text or HTML, for a module
)

// Once gives what a module makes of the message. It runs for a message that comes in, and only the first time that a rule asks,
// even if the change starts over. After that this gives what was kept, and nothing if that is of another version of the module.
// A module that crashes, or gives what it can't, gives nothing.
func (p *placing) Once(ctx context.Context, m manifest.Manifest, read func(manifest.Parts) map[string]any) rules.Values {
	kept, had := p.gave[m.Module]
	if !had && !p.again {
		var why string
		if kept, why = p.result(m, read); why != "" {
			slog.ErrorContext(ctx, "a module failed", "module", m.Module, "message", p.message, "why", why)
		}
		p.gave[m.Module] = kept
	}
	if numberOf(kept["version"]) != int64(m.Version) {
		return nil
	}
	values, stored := rules.Values{}, fields(kept["values"])
	for _, v := range m.Variables {
		if value := stored[v.Key]; value != nil {
			values[v.Key] = keeping[v.Kind].read(value)
		}
	}
	return values
}

// result runs a module, and gives what to keep, or why it failed.
func (p *placing) result(m manifest.Manifest, read func(manifest.Parts) map[string]any) (kept rows.Item, why string) {
	defer func() {
		if r := recover(); r != nil {
			kept, why = nil, fmt.Sprintf("it crashed with a %T", r) // not what r says, as that could have something of the message
		}
	}()
	values := rows.Item{}
	for key, value := range read(p.parts(m)) {
		i := slices.IndexFunc(m.Variables, func(v manifest.Variable) bool { return v.Key == key })
		if i < 0 {
			return nil, "it gave a value that its manifest hasn't"
		}
		if values[key] = keeping[m.Variables[i].Kind].write(m.Variables[i].Type, value); values[key] == nil {
			return nil, "a value isn't what its manifest says"
		}
	}
	kept = rows.Item{"module": rows.Text(m.Module), "version": rows.Number(int64(m.Version)), "values": mapValue(values)}
	if rows.ValueSize(mapValue(kept)) > maxResultBytes {
		return nil, "it gave too much"
	}
	return kept, ""
}

// parts are those of the message that a module asks for.
func (p *placing) parts(m manifest.Manifest) manifest.Parts {
	all := manifest.Parts{
		manifest.Subject:   p.envelope.Title,
		manifest.PlainText: cut(p.content.Text.Body), manifest.HTML: cut(p.content.Display.HTML),
	}
	return maps.Collect(func(yield func(manifest.Part, string) bool) {
		for _, arg := range m.Args {
			for _, part := range arg.Reads {
				if !yield(part, all[part]) {
					return
				}
			}
		}
	})
}

// cut is as much of the start of a text as a module gets.
func cut(text string) string {
	if len(text) <= maxPartBytes {
		return text
	}
	end := maxPartBytes
	for !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end]
}

// results are all that is kept, for the message's row, in the order of the modules' names.
func (d *delivery) results() []types.AttributeValue {
	var all []types.AttributeValue
	for _, name := range slices.Sorted(maps.Keys(d.gave)) {
		if d.gave[name] != nil {
			all = append(all, mapValue(d.gave[name]))
		}
	}
	return all
}

// resultsOf reads those from the message's row.
func resultsOf(message rows.Item) map[string]rows.Item {
	all := map[string]rows.Item{}
	for _, one := range list(message[keptResults]) {
		all[text(fields(one)["module"])] = fields(one)
	}
	return all
}

// keeper writes a value of one kind for a row, or gives nil if it isn't of that type, and reads it again.
type keeper struct {
	write func(is manifest.Type, value any) types.AttributeValue
	read  func(types.AttributeValue) any
}

// keeping has the kinds that these modules can give so far.
var keeping = map[manifest.Kind]keeper{
	manifest.Text: {
		func(_ manifest.Type, value any) types.AttributeValue {
			if v, ok := value.(string); ok {
				return rows.Text(v)
			}
			return nil
		},
		func(value types.AttributeValue) any { return text(value) },
	},
	manifest.Choice: {
		func(is manifest.Type, value any) types.AttributeValue {
			if v, ok := value.(string); ok && slices.Contains(is.Values, v) {
				return rows.Text(v)
			}
			return nil
		},
		func(value types.AttributeValue) any { return text(value) },
	},
	manifest.About: {
		func(_ manifest.Type, value any) types.AttributeValue {
			if v, ok := value.(contract.About); ok && canBeAbout(v) {
				return aboutValue(v)
			}
			return nil
		},
		func(value types.AttributeValue) any { return *lists.About(value) },
	},
}

var aLink = regexp.MustCompile(`^https://[!-~]+$`)

// canBeAbout says whether the contract would take this from a type.
func canBeAbout(a contract.About) bool {
	fits := func(text string, least, most int) bool {
		n := utf8.RuneCountInString(text)
		return n >= least && n <= most && utf8.ValidString(text)
	}
	return fits(a.Key, 1, 1000) && fits(a.Name, 1, 500) && fits(a.Says, 0, 200) &&
		slices.Contains([]contract.State{contract.StateGood, contract.StateBad, contract.StateWaiting, contract.StateNone}, a.State) &&
		(a.Link == "" || len(a.Link) <= 2048 && aLink.MatchString(a.Link))
}

// aboutValue is as messageRow has it.
func aboutValue(a contract.About) types.AttributeValue {
	value := rows.Item{"key": rows.Text(a.Key), "name": rows.Text(a.Name), "state": rows.Text(string(a.State))}
	if a.Says != "" {
		value["says"] = rows.Text(a.Says)
	}
	if a.Link != "" {
		value["link"] = rows.Text(a.Link)
	}
	return mapValue(value)
}
