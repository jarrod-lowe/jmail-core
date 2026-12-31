// Package github is the module that knows the emails that GitHub sends: "GitHub" in MODULES.md describes it. A rule finds which
// emails those are, as this doesn't ask who sent one.
//
// A stranger can write a title, a comment and the name of a branch, and so most of a subject and of a text. GitHub itself puts
// the repository in front of the subject, and the number or the commit after it. So those are all that a link is made from.
package github

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/modules/manifest"
)

// The names of the values, and what the choices can be.
const (
	kind, result, repo, workflow, branch, about = "kind", "result", "repo", "workflow", "branch", "about"

	build, pullRequest, issue                          = "build", "pullRequest", "issue"
	failed, cancelled, failedAtStartup, merged, closed = "failed", "cancelled", "failedAtStartup", "merged", "closed"
)

// Manifest is what the module says of itself.
var Manifest = manifest.Manifest{
	Module: "github", ContractVersion: manifest.Version, Version: 1,
	Args: []manifest.Arg{{
		Key: "message", Type: manifest.Type{Kind: manifest.Message}, Needed: true,
		Reads: []manifest.Part{manifest.Subject, manifest.PlainText, manifest.HTML},
	}},
	Variables: []manifest.Variable{
		{Key: kind, Type: manifest.Type{Kind: manifest.Choice, Values: []string{build, pullRequest, issue}}},
		{Key: result, Type: manifest.Type{Kind: manifest.Choice, Values: []string{failed, cancelled, failedAtStartup, merged, closed}}},
		{Key: repo, Type: manifest.Type{Kind: manifest.Text}},
		{Key: workflow, Type: manifest.Type{Kind: manifest.Text}},
		{Key: branch, Type: manifest.Type{Kind: manifest.Text}},
		{Key: about, Type: manifest.Type{Kind: manifest.About}},
	},
}

// So that all of the values together stay under what core keeps of a module.
const (
	longestName  = 500 // characters that the contract takes for the name of what a message is about
	longestKey   = 500 // bytes of a name in a key
	longestValue = 255 // bytes of a workflow or a branch, which is the most that a branch can have
)

const site = "https://github.com/"

var (
	inRepo   = regexp.MustCompile(`^(Re: )?\[([A-Za-z0-9][A-Za-z0-9_-]{0,38}/[A-Za-z0-9._-]{1,100})\] `)
	numbered = regexp.MustCompile(`^(.*\S) \((PR|Issue) #([1-9][0-9]{0,11})\)$`)
	ofRun    = regexp.MustCompile(`^(PR run|Run) (failed at startup|failed|cancelled): (.*\S) \([0-9a-f]{7,40}\)$`)
	firstOf  = regexp.MustCompile(`^\[(\S+)\] (.+) workflow run(, Attempt #[0-9]+)?$`)
	attempt  = regexp.MustCompile(`, Attempt #[0-9]+$`)
	over     = regexp.MustCompile(`^(Merged|Closed) #([0-9]+)(?: into \S+| (as [a-z ]{1,40}?)(?: via #[0-9]+)?)?\.$`)
	aRun     = regexp.MustCompile(`href="https://github\.com/([A-Za-z0-9_-]+/[A-Za-z0-9._-]+)/actions/runs/([0-9]{1,20})["?]`)
)

// Read gives what an email from GitHub says. Whatever isn't sure is missing.
func Read(of manifest.Parts) map[string]any {
	subject := of[manifest.Subject]
	start := inRepo.FindStringSubmatch(subject)
	if start == nil || strings.HasSuffix(start[2], "/.") || strings.HasSuffix(start[2], "/..") {
		return nil
	}
	isAnswer, in, rest := start[1] != "", start[2], subject[len(start[0]):]
	values := map[string]any{repo: in}
	if m := numbered.FindStringSubmatch(rest); m != nil {
		values[about] = readNumbered(values, isAnswer, in, rest, m[2], m[3], of[manifest.PlainText])
	} else if m := ofRun.FindStringSubmatch(rest); m != nil && !isAnswer { // an answer is to somebody's comment on a commit
		values[about] = readBuild(values, in, m[1], m[2], m[3], of)
	}
	return values
}

// readNumbered reads an email about a pull request or an issue.
func readNumbered(values map[string]any, isAnswer bool, in, name, what, number, text string) contract.About {
	is := contract.About{Key: "github:" + in + ":" + number, Name: first(longestName, name), State: contract.StateNone}
	values[kind], is.Link = issue, site+in+"/issues/"+number
	if what == "PR" {
		values[kind], is.Link = pullRequest, site+in+"/pull/"+number
	}
	// GitHub says this and no more, but for what is under the line. The first email has what somebody wrote instead, and a comment
	// starts with who made it.
	says, under, _ := strings.Cut(text, "\n")
	m := over.FindStringSubmatch(says)
	if !isAnswer || m == nil || m[2] != number || !strings.HasPrefix(strings.TrimSpace(under)+"—", "—") {
		return is
	}
	switch {
	case m[1] == "Closed":
		values[result], is.Says = closed, strings.TrimSpace("Closed "+m[3])
	case what == "PR":
		values[result], is.Says, is.State = merged, "Merged", contract.StateGood
	}
	return is
}

// readBuild reads an email about a run of a workflow, whose name is that of the workflow, and then of the branch or the pull
// request.
func readBuild(values map[string]any, in, of, how, name string, parts manifest.Parts) contract.About {
	work, on := split(in, name, parts[manifest.PlainText])
	if work != "" {
		name = work + " - " + on // less which attempt it is, as that is about the same thing
	}
	is := contract.About{Name: first(longestName, name), State: contract.StateBad}
	values[kind] = build
	switch how {
	case "failed":
		values[result], is.Says = failed, "Failed"
	case "failed at startup":
		values[result], is.Says = failedAtStartup, "Failed at startup"
	default:
		values[result], is.Says, is.State = cancelled, "Cancelled", contract.StateNone
	}
	key := "run"
	if of == "PR run" {
		key = "pr-run"
	}
	is.Key = "github:" + in + ":" + key + ":" + short(name)
	if work != "" && len(work) <= longestValue {
		values[workflow] = work
	}
	if on != "" && len(on) <= longestValue && of == "Run" { // that of a pull request isn't in the email
		values[branch] = on
	}
	is.Link = linkToRun(in, parts[manifest.HTML])
	return is
}

// split gives the workflow and what comes after it, or nothing if that isn't sure, as both can have a dash in them. The text's
// first line has the name of the workflow alone, and both say which attempt it is from the second on.
func split(in, name, text string) (work, on string) {
	line, _, _ := strings.Cut(text, "\n")
	if m := firstOf.FindStringSubmatch(line); m != nil {
		if on, is := strings.CutPrefix(name, m[2]+m[3]+" - "); is && m[1] == in {
			return m[2], on
		}
		return "", ""
	}
	if strings.Count(name, " - ") == 1 {
		work, on, _ = strings.Cut(name, " - ")
	}
	return attempt.ReplaceAllString(work, ""), on
}

// linkToRun gives the link to the one run of this repository that the page links to, less all that GitHub adds to it, which can
// say whose email it was.
func linkToRun(in, html string) string {
	found := ""
	for _, m := range aRun.FindAllStringSubmatch(html, -1) {
		if m[1] != in {
			continue
		}
		if found != "" && m[2] != found {
			return ""
		}
		found = m[2]
	}
	if found == "" {
		return ""
	}
	return site + in + "/actions/runs/" + found
}

// short is a name for a key: itself, or a hash of it if it is long.
func short(name string) string {
	if len(name) <= longestKey {
		return name
	}
	hash := sha256.Sum256([]byte(name))
	return hex.EncodeToString(hash[:])
}

// first is the start of a text, up to so many characters.
func first(most int, text string) string {
	for i := range text {
		if most == 0 {
			return text[:i]
		}
		most--
	}
	return text
}
