package github

import (
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/modules/manifest"
)

// Everything here is made up, but for the words that GitHub puts round it.

const (
	settings = `<a href="https://github.com/settings/notifications">Manage</a>`
	run      = `<p><a href="https://github.com/ana/site/actions/runs/123?source=mail&amp;token=SECRET">View workflow run</a></p>` + settings
	runLink  = "https://github.com/ana/site/actions/runs/123"
	foot     = "\n\n—\nView it on GitHub."
)

func of(subject, text, html string) manifest.Parts {
	return manifest.Parts{manifest.Subject: subject, manifest.PlainText: text, manifest.HTML: html}
}

func ran(workflow string) string {
	return "[ana/site] " + workflow + " workflow run\n\n" + workflow + ": Some jobs were not successful" + foot
}

// buildOf is what a build gives, less workflow and branch.
func buildOf(result, key, name string, state contract.State, says, link string) map[string]any {
	return map[string]any{"kind": "build", "result": result, "repo": "ana/site",
		"about": contract.About{Key: "github:ana/site:" + key + ":" + name, Name: name, State: state, Says: says, Link: link}}
}

func with(values map[string]any, more ...string) map[string]any {
	all := maps.Clone(values)
	for i := 0; i < len(more); i += 2 {
		all[more[i]] = more[i+1]
	}
	return all
}

// numberOf is what a pull request or an issue gives.
func numberOf(kind, result, name string, state contract.State, says, link string) map[string]any {
	all := map[string]any{"kind": kind, "repo": "ana/site",
		"about": contract.About{Key: "github:ana/site:33", Name: name, State: state, Says: says, Link: link}}
	if result != "" {
		all["result"] = result
	}
	return all
}

func TestWhatItReads(t *testing.T) {
	const pull, issue = "https://github.com/ana/site/pull/33", "https://github.com/ana/site/issues/33"
	const bad, good, none = contract.StateBad, contract.StateGood, contract.StateNone
	onlyRepo := map[string]any{"repo": "ana/site"}
	for name, c := range map[string]struct {
		parts manifest.Parts
		want  map[string]any
	}{
		"a build failed": {of("[ana/site] Run failed: CI - main (abc1234)", ran("CI"), run),
			with(buildOf("failed", "run", "CI - main", bad, "Failed", runLink), "workflow", "CI", "branch", "main")},
		"it was cancelled": {of("[ana/site] Run cancelled: CI - main (abc1234)", ran("CI"), run),
			with(buildOf("cancelled", "run", "CI - main", none, "Cancelled", runLink), "workflow", "CI", "branch", "main")},
		"it didn't start": {of("[ana/site] Run failed at startup: CI - main (abc1234)", ran("CI"), run),
			with(buildOf("failedAtStartup", "run", "CI - main", bad, "Failed at startup", runLink), "workflow", "CI", "branch", "main")},
		"another attempt": {of("[ana/site] Run failed: CI, Attempt #2 - main (abc1234)", "[ana/site] CI workflow run, Attempt #2\n\nCI", run),
			with(buildOf("failed", "run", "CI - main", bad, "Failed", runLink), "workflow", "CI", "branch", "main")},
		"another attempt, of which its text says nothing": {of("[ana/site] Run failed: CI, Attempt #2 - main (abc1234)", "", run),
			with(buildOf("failed", "run", "CI - main", bad, "Failed", runLink), "workflow", "CI", "branch", "main")},
		"dashes in both": {of("[ana/site] Run failed: Prod - Deploy - fix - it (abc1234)", ran("Prod - Deploy"), run),
			with(buildOf("failed", "run", "Prod - Deploy - fix - it", bad, "Failed", runLink), "workflow", "Prod - Deploy", "branch", "fix - it")},
		"for a pull request": {of("[ana/site] PR run failed: Prod - Plan - Add a door (abc1234)", ran("Prod - Plan"), run),
			with(buildOf("failed", "pr-run", "Prod - Plan - Add a door", bad, "Failed", runLink), "workflow", "Prod - Plan")},
		"its text says nothing, and there is only one way": {of("[ana/site] Run failed: CI - main (abc1234)", "", run),
			with(buildOf("failed", "run", "CI - main", bad, "Failed", runLink), "workflow", "CI", "branch", "main")},
		"its text says nothing, and there are two ways": {of("[ana/site] Run failed: CI - a - b (abc1234)", "", ""),
			buildOf("failed", "run", "CI - a - b", bad, "Failed", "")},
		"its text is of another workflow": {of("[ana/site] Run failed: CI - main (abc1234)", ran("C"), run),
			buildOf("failed", "run", "CI - main", bad, "Failed", runLink)},
		"its text is of another repository": {of("[ana/site] Run failed: CI - a - b (abc1234)", strings.Replace(ran("CI"), "ana/", "ben/", 1), run),
			buildOf("failed", "run", "CI - a - b", bad, "Failed", runLink)},

		"a link to another repository": {of("[ana/site] Run failed: CI - main (abc1234)", ran("CI"), strings.Replace(run, "ana/site", "ben/site", 1)),
			with(buildOf("failed", "run", "CI - main", bad, "Failed", ""), "workflow", "CI", "branch", "main")},
		"a link that comes first to another": {of("[ana/site] Run failed: CI - main (abc1234)", ran("CI"), strings.Replace(run, "ana/site", "ben/site", 1)+run),
			with(buildOf("failed", "run", "CI - main", bad, "Failed", runLink), "workflow", "CI", "branch", "main")},
		"links to two runs": {of("[ana/site] Run failed: CI - main (abc1234)", ran("CI"), run+strings.Replace(run, "123", "1234", 1)),
			with(buildOf("failed", "run", "CI - main", bad, "Failed", ""), "workflow", "CI", "branch", "main")},
		"a link to another site": {of("[ana/site] Run failed: CI - main (abc1234)", ran("CI"), strings.Replace(run, "github.com", "github.com.example", 1)),
			with(buildOf("failed", "run", "CI - main", bad, "Failed", ""), "workflow", "CI", "branch", "main")},
		"a link that is only text": {of("[ana/site] Run failed: CI - main (abc1234)", ran("CI"), runLink),
			with(buildOf("failed", "run", "CI - main", bad, "Failed", ""), "workflow", "CI", "branch", "main")},

		"merged": {of("Re: [ana/site] Add a door (PR #33)", "Merged #33 into main."+foot, ""),
			numberOf("pullRequest", "merged", "Add a door (PR #33)", good, "Merged", pull)},
		"closed": {of("Re: [ana/site] Add a door (PR #33)", "Closed #33.", ""),
			numberOf("pullRequest", "closed", "Add a door (PR #33)", none, "Closed", pull)},
		"an issue is done": {of("Re: [ana/site] It creaks (Issue #33)", "Closed #33 as completed."+foot, ""),
			numberOf("issue", "closed", "It creaks (Issue #33)", none, "Closed as completed", issue)},
		"by a pull request": {of("Re: [ana/site] It creaks (Issue #33)", "Closed #33 as completed via #35."+foot, ""),
			numberOf("issue", "closed", "It creaks (Issue #33)", none, "Closed as completed", issue)},
		"or won't be": {of("Re: [ana/site] It creaks (Issue #33)", "Closed #33 as not planned."+foot, ""),
			numberOf("issue", "closed", "It creaks (Issue #33)", none, "Closed as not planned", issue)},
		"new": {of("[ana/site] Add a door (PR #33)", "This adds a door.", ""),
			numberOf("pullRequest", "", "Add a door (PR #33)", none, "", pull)},

		// What a stranger can write.
		"a new one that says it is merged": {of("[ana/site] Add a door (PR #33)", "Merged #33 into main."+foot, ""),
			numberOf("pullRequest", "", "Add a door (PR #33)", none, "", pull)},
		"more is under it": {of("Re: [ana/site] Add a door (PR #33)", "Merged #33 into main.\n\nHa"+foot, ""),
			numberOf("pullRequest", "", "Add a door (PR #33)", none, "", pull)},
		"another one is merged": {of("Re: [ana/site] Add a door (PR #33)", "Merged #34 into main."+foot, ""),
			numberOf("pullRequest", "", "Add a door (PR #33)", none, "", pull)},
		"an issue can't be merged": {of("Re: [ana/site] It creaks (Issue #33)", "Merged #33 into main."+foot, ""),
			numberOf("issue", "", "It creaks (Issue #33)", none, "", issue)},
		"a title like a build's": {of("[ana/site] Run failed: CI - main (abc1234) (PR #33)", ran("CI"), run),
			numberOf("pullRequest", "", "Run failed: CI - main (abc1234) (PR #33)", none, "", pull)},
		"a title with another number": {of("[ana/site] See ben/other (Issue #1) (PR #33)", "", ""),
			numberOf("pullRequest", "", "See ben/other (Issue #1) (PR #33)", none, "", pull)},
		"an answer about a commit that is like a build": {of("Re: [ana/site] Run failed: CI - main (abc1234)", ran("CI"), run), onlyRepo},

		// Nothing is guessed about these.
		"a discussion":             {of("Re: [ana/site] How? (Discussion #33)", "Closed #33 as resolved."+foot, ""), onlyRepo},
		"a build that worked":      {of("[ana/site] Run succeeded: CI - main (abc1234)", ran("CI"), run), onlyRepo},
		"something else":           {of("[ana/site] Your repository has a security vulnerability", "", ""), onlyRepo},
		"no repository":            {of("[ana] A security advisory", "", ""), nil},
		"it is not at the start":   {of("Look at [ana/site] Add a door (PR #33)", "", ""), nil},
		"one that there can't be":  {of("[ana/..] Add a door (PR #33)", "", ""), nil},
		"nor this":                 {of("[ana/site/../../ben/x] Add a door (PR #33)", "", ""), nil},
		"a number that can't be":   {of("[ana/site] Add a door (PR #0)", "", ""), onlyRepo},
		"nothing at all":           {nil, nil},
		"two lines in the subject": {of("[ana/site] Add a door\n(PR #33)", "", ""), onlyRepo},
		"a workflow with no names": {of("[ana/site] Run failed:  (abc1234)", "", ""), onlyRepo},
	} {
		if got := Read(c.parts); !(len(got) == 0 && len(c.want) == 0) && !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: it gives\n%v, not\n%v", name, got, c.want)
		}
	}
}

// Two long names that start alike are two things, and neither breaks what core takes.
func TestLongNames(t *testing.T) {
	long := strings.Repeat("é", 700)
	a := Read(of("[ana/site] Run failed: CI - "+long+"a (abc1234)", ran("CI"), run))
	b := Read(of("[ana/site] Run failed: CI - "+long+"b (abc1234)", ran("CI"), run))
	checkFits(t, a)
	checkFits(t, b)
	if a["about"].(contract.About).Key == b["about"].(contract.About).Key {
		t.Error("both have one key")
	}
	if a["branch"] != nil || a["workflow"] != "CI" {
		t.Error("it doesn't leave out just the name that is too long")
	}
}
