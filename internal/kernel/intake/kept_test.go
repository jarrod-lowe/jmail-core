package intake

import (
	"context"
	"encoding/json/v2"
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	registered "github.com/jarrod-lowe/jmail-core/internal/kernel/modules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/modules/github"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/modules/manifest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownrules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// fromGitHub is the nth message of a conversation, as GitHub would send it.
func fromGitHub(t *testing.T, n int, title, text, html string) *message {
	t.Helper()
	m := said(t, n, "github")
	e := &m.envelope
	e.Title, e.SenderKind, e.About = title, contract.SenderBulk, nil
	e.Participants[0].Address.Value = "notifications@github.com"
	content, err := json.Marshal(contract.Content{
		ContractVersion: 1, Display: contract.Display{Text: text, HTML: html}, Text: contract.Text{Body: text, Full: text},
	})
	if err != nil {
		t.Fatal(err)
	}
	m.files, e.Files = nil, nil
	m.add("raw", contract.FileRaw, []byte("made up"))
	m.content(zipped(t, string(content)))
	return m
}

func aBuild(t *testing.T, n int) *message {
	return fromGitHub(t, n, "[ana/site] Run failed: CI - main (abc1234)", "[ana/site] CI workflow run\n\nCI: All jobs have failed",
		`<a href="https://github.com/ana/site/actions/runs/123?token=SECRET">View workflow run</a>`)
}

func aMerge(t *testing.T, n int) *message {
	return fromGitHub(t, n, "Re: [ana/site] Add a door (PR #33)", "Merged #33 into main.\n\n—\nView it on GitHub.", "")
}

var (
	theBuild = &contract.About{Key: "github:ana/site:run:CI - main", Name: "CI - main", State: contract.StateBad, Says: "Failed",
		Link: "https://github.com/ana/site/actions/runs/123"}
	theMerge = &contract.About{Key: "github:ana/site:33", Name: "Add a door (PR #33)", State: contract.StateGood, Says: "Merged",
		Link: "https://github.com/ana/site/pull/33"}
)

// isAbout checks what the message's row and its thread's say.
func (w *world) isAbout(what string, row rows.Item, got Committed, kind contract.SenderKind, about *contract.About) {
	w.Helper()
	if k, is := lists.Sender(mapValue(row)); k != kind || !reflect.DeepEqual(is, about) {
		w.Errorf("%s: the message is of the kind %s, about %+v", what, k, is)
	}
	if k, is := lists.Sender(w.rowOf(got.ThreadID)[lists.NewestIn]); k != kind || !reflect.DeepEqual(is, about) {
		w.Errorf("%s: the thread is of the kind %s, about %+v", what, k, is)
	}
}

// The done-when of step 5.8: a build email from GitHub says what it is about, and that it failed.
func TestTheRuleGitHub(t *testing.T) {
	w := newWorld(t)
	row, first := w.stores(aBuild(t, 0))
	w.isAbout("a build", row, first, contract.SenderNotification, theBuild)
	decided(t, row, "join", "core") // it only marks, and the rules below still run
	w.isRead(first, false, false)
	w.hasLabels(first.ThreadID, map[string]string{})
	same(t, "what is kept", rows.Item{"modules": row["modules"]}, rows.Item{"modules": listOf([]types.AttributeValue{mapValue(rows.Item{
		"module": rows.Text("github"), "version": rows.Number(1), "values": mapValue(rows.Item{
			"kind": rows.Text("build"), "result": rows.Text("failed"), "repo": rows.Text("ana/site"), "workflow": rows.Text("CI"), "branch": rows.Text("main"),
			"about": aboutValue(*theBuild),
		}),
	})})})

	w.movedTo(first.ThreadID, "archive")
	row, next := w.stores(aMerge(t, 1))
	decided(t, row, "join", "back-again")
	w.isAbout("a merge", row, next, contract.SenderNotification, theMerge)

	other := fromGitHub(t, 2, "[ana] Something else", "", "")
	row, got := w.stores(other)
	w.isAbout("something else", row, got, contract.SenderNotification, nil)

	forged := aBuild(t, 3)
	forged.envelope.SenderVerified = contract.VerifiedNo
	row, got = w.stores(forged)
	w.isAbout("one that somebody forged", row, got, contract.SenderBulk, nil)
	if row["modules"] != nil {
		t.Error("the module ran for it")
	}

	suspect := aBuild(t, 4)
	suspect.envelope.Variables[contract.VariableSuspect] = true
	row, got = w.stores(suspect)
	w.isAbout("a suspect one", row, got, contract.SenderBulk, nil)
}

// A move runs the rules again. They see what the module gave when the message came, and nothing if that isn't there.
func TestAMoveUsesWhatAModuleGave(t *testing.T) {
	w := newWorld(t)
	row, stored := w.stores(aMerge(t, 0))
	w.has(rules.Rule{ID: "merged", Steps: []rules.Step{
		{Run: "github", Args: map[string]any{"message": ref("trigger.message")}},
		{If: []any{"github.result", "is", []any{"merged"}}},
		{Do: "setMessage", Args: map[string]any{"message": ref("trigger.message"), "about": ref("github.about")}},
		{Run: "message", Args: map[string]any{"message": ref("trigger.message")}},
		{Do: "moveThread", Args: map[string]any{"thread": ref("message.thread"), "place": id("desk")}},
	}})
	files := len(w.bucket.Files())
	with := func(change func(rows.Item)) rows.Item {
		part := needed(row)
		one := maps.Clone(fields(list(part["modules"])[0]))
		change(one)
		part["modules"] = listOf([]types.AttributeValue{mapValue(one)})
		return part
	}
	for name, c := range map[string]struct {
		message rows.Item
		place   string
	}{
		"as it was kept":  {needed(row), "desk"},
		"another version": {with(func(one rows.Item) { one["version"] = rows.Number(2) }), "archive"},
		"another module":  {with(func(one rows.Item) { one["module"] = rows.Text("other") }), "archive"},
		"nothing kept":    {rows.Item{rows.PK: row[rows.PK], "direction": row["direction"]}, "archive"},
	} {
		if place := lists.Place(w.again(stored.ThreadID, "archive", c.message)); place != c.place {
			t.Errorf("%s: it is in %s", name, place)
		}
	}
	if len(w.bucket.Files()) != files {
		t.Error("a move wrote a file")
	}
}

// made is a placing for a message, as it comes in.
func made(content contract.Content) *placing {
	return &placing{delivery: &delivery{envelope: contract.Envelope{Title: "A title"}, content: content, gave: map[string]rows.Item{}}}
}

func TestAModuleRunsOnce(t *testing.T) {
	m := manifest.Manifest{Module: "made-up", Version: 1,
		Args: []manifest.Arg{{Key: "message", Reads: []manifest.Part{manifest.Subject, manifest.HTML}}},
		Variables: []manifest.Variable{
			{Key: "a", Type: manifest.Type{Kind: manifest.Text}}, {Key: "b", Type: manifest.Type{Kind: manifest.Choice, Values: []string{"x"}}},
			{Key: "c", Type: manifest.Type{Kind: manifest.About}},
		}}
	long := strings.Repeat("a", maxPartBytes-1) + "é"
	for name, c := range map[string]struct {
		gives, want map[string]any
	}{
		"all of them":                {map[string]any{"a": "1", "b": "x", "c": *theBuild}, map[string]any{"a": "1", "b": "x", "c": *theBuild}},
		"some":                       {map[string]any{"a": "1"}, map[string]any{"a": "1"}},
		"none":                       {nil, nil},
		"one that it hasn't":         {map[string]any{"a": "1", "d": "1"}, nil},
		"another kind":               {map[string]any{"a": 1.0}, nil},
		"no such choice":             {map[string]any{"b": "y"}, nil},
		"about what can't be":        {map[string]any{"a": "1", "c": contract.About{Key: "k", Name: "n", State: "odd"}}, nil},
		"too much":                   {map[string]any{"a": strings.Repeat("a", maxResultBytes)}, nil},
		"it crashes":                 {map[string]any{"a": "crash"}, nil},
		"about, but not as a struct": {map[string]any{"c": theBuild}, nil},
	} {
		ran, p := 0, made(contract.Content{Display: contract.Display{HTML: long}, Text: contract.Text{Body: "Not for it"}})
		read := func(got manifest.Parts) map[string]any {
			ran++
			if want := (manifest.Parts{manifest.Subject: "A title", manifest.HTML: long[:maxPartBytes-1]}); !reflect.DeepEqual(got, want) {
				t.Errorf("%s: it gets %d parts, with %q", name, len(got), got[manifest.Subject])
			}
			if c.gives["a"] == "crash" {
				panic("made up")
			}
			return c.gives
		}
		for range 2 {
			if got := p.Once(t.Context(), m, read); !(len(got) == 0 && c.want == nil) && !reflect.DeepEqual(map[string]any(got), c.want) {
				t.Errorf("%s: it gives %v", name, got)
			}
		}
		if ran != 1 {
			t.Errorf("%s: it ran %d times", name, ran)
		}
	}
}

// If the rules change while a message is being stored, the change starts over, and a module doesn't run again.
func TestAModuleRunsOnceWhenACommitStartsOver(t *testing.T) {
	w := newWorld(t)
	runs, got := 0, gives(t, "github")
	was := modules["message"]
	modules["message"] = func(p *placing, ctx context.Context, args rules.Values) (rules.Values, error) {
		if runs++; runs == 1 {
			_, err := w.ruleChanger().Change(ctx, "join", ownrules.Change{Name: new("Another name")})
			w.must(err)
		}
		if len(*got) > 0 {
			p.content = contract.Content{} // so that running it again would show
		}
		return was(p, ctx, args)
	}
	defer func() { modules["message"] = was }()
	row, stored := w.stores(aBuild(t, 0))
	w.isAbout("a build", row, stored, contract.SenderNotification, theBuild)
	if len(*got) != 2 {
		t.Errorf("the rules ran %d times", len(*got))
	}
}

// Every module that core runs once gives only what can be kept, and the most that GitHub's gives fits.
func TestWhatModulesGiveCanBeKept(t *testing.T) {
	for _, m := range registered.All {
		for _, arg := range m.Args {
			for _, v := range m.Variables {
				if len(arg.Reads) > 0 && keeping[v.Kind].write == nil {
					t.Errorf("%s.%s is of the kind %s, which can't be kept yet", m.Module, v.Key, v.Kind)
				}
			}
		}
	}
	repo, long, biggest := strings.Repeat("a", 39)+"/"+strings.Repeat("b", 100), strings.Repeat("😀", 5000), 0
	for _, c := range [][2]string{{strings.Repeat("w", 255), strings.Repeat("m", 242)}, {long[:252], long}, {long, long}} {
		work, name := c[0], c[0]+" - "+c[1]
		p := made(contract.Content{
			Text:    contract.Text{Body: "[" + repo + "] " + work + " workflow run"},
			Display: contract.Display{HTML: `<a href="https://github.com/` + repo + `/actions/runs/12345678901234567890">`},
		})
		p.envelope.Title = "[" + repo + "] Run failed at startup: " + name + " (abc1234)"
		if got := p.Once(t.Context(), github.Manifest, github.Read); got["about"] == nil {
			t.Error("the module failed")
		}
		biggest = max(biggest, rows.ValueSize(mapValue(p.gave["github"])))
	}
	t.Logf("the most that it gives is %d bytes", biggest)
}

// What a module can say that a message is about is what a type can.
func TestWhatAMessageCanBeAbout(t *testing.T) {
	text := func(n int) string { return strings.Repeat("ā", n) }
	link := func(n int) string { return "https://" + strings.Repeat("a", n-8) }
	for _, change := range []func(*contract.About){
		func(*contract.About) {},
		func(a *contract.About) { a.Key = "" }, func(a *contract.About) { a.Key = text(1000) }, func(a *contract.About) { a.Key = text(1001) },
		func(a *contract.About) { a.Name = "" }, func(a *contract.About) { a.Name = text(500) }, func(a *contract.About) { a.Name = text(501) },
		func(a *contract.About) { a.State = "waiting" }, func(a *contract.About) { a.State = "odd" },
		func(a *contract.About) { a.Says = "" }, func(a *contract.About) { a.Says = text(200) }, func(a *contract.About) { a.Says = text(201) },
		func(a *contract.About) { a.Link = "" }, func(a *contract.About) { a.Link = link(2048) }, func(a *contract.About) { a.Link = link(2049) },
		func(a *contract.About) { a.Link = "http://madeup.example" }, func(a *contract.About) { a.Link = "https://a b" },
	} {
		a := *theBuild
		change(&a)
		e := aBuild(t, 0).envelope
		e.About = &a
		data, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		_, err = contract.ParseEnvelope(data)
		if can := canBeAbout(a); can != (err == nil) {
			t.Errorf("a module can say it: %t, and a type: %v", can, err)
		}
	}
}

// The first rule to say what a message is about decides, and only with what a module gave.
func TestARuleThatSetsWhatAMessageIsAbout(t *testing.T) {
	give := func(name string, value any) {
		modules[name] = func(*placing, context.Context, rules.Values) (rules.Values, error) {
			return rules.Values{"about": value}, nil
		}
		t.Cleanup(func() { delete(modules, name) })
	}
	give("build", *theBuild)
	give("merge", *theMerge)
	give("nothing", nil)
	give("text", "a build")
	for name, c := range map[string]struct {
		from []string
		want *contract.About
	}{
		"the first counts": {[]string{"build", "merge"}, theBuild}, "one with nothing": {[]string{"nothing", "merge"}, theMerge},
		"it is only text": {[]string{"text", "merge"}, theMerge}, "nobody knows": {[]string{"nothing"}, about(0)},
	} {
		w := newWorld(t)
		var all []rules.Rule
		for _, module := range c.from {
			all = append(all, rules.Rule{ID: "r-" + module, Steps: []rules.Step{{Run: module}, sets(map[string]any{"about": ref(module + ".about")})}})
		}
		w.has(all...)
		row, got := w.stores(said(t, 0, "ana"))
		w.isAbout(name, row, got, contract.SenderNotification, c.want)
	}
	modules["crash"] = func(*placing, context.Context, rules.Values) (rules.Values, error) { panic("made up") }
	defer delete(modules, "crash")
	after(t, rules.Rule{ID: "crash", Steps: []rules.Step{{Run: "crash"}}})
	w := newWorld(t)
	w.has(rules.Rule{ID: "r", Steps: []rules.Step{{Run: "build"}, sets(map[string]any{"about": ref("build.about")})}})
	row, got := w.stores(said(t, 0, "ana"))
	w.isAbout("a crash", row, got, contract.SenderNotification, about(0))
}
