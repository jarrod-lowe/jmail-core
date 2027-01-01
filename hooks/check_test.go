// Package hooks_test tests the repository's own hooks.
package hooks_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	generatedFile = "rdk-managed/terraform/main.tf.json"
	noModules     = `{"terraform": {}}`
	fine          = "kind: environment\nname: test\n"
)

// runCheck runs hooks/check with dir as the working directory, as rdk runs it from the
// root of the repository. It returns the exit code and the two outputs.
func runCheck(t *testing.T, dir string, env ...string) (code int, stdout, stderr string) {
	t.Helper()
	script, err := filepath.Abs("check")
	if err != nil {
		t.Fatal(err)
	}
	// go test keeps old results until a file that the test itself looked at changes.
	if _, err := os.Stat(script); err != nil {
		t.Fatal(err)
	}
	var out, errOut strings.Builder
	cmd := exec.Command(script)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Fatal(err)
		}
	}
	return cmd.ProcessState.ExitCode(), out.String(), errOut.String()
}

// repo makes a directory that holds the files, by their paths.
func repo(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func wantPass(t *testing.T, dir string) {
	t.Helper()
	code, stdout, stderr := runCheck(t, dir)
	if code != 0 || stderr != "" {
		t.Fatalf("exit code %d, want 0 and no errors; stderr:\n%s", code, stderr)
	}
	if strings.Count(stdout, "\n") != 1 {
		t.Errorf("want one line of output, got %q", stdout)
	}
}

func wantFail(t *testing.T, dir string, says ...string) {
	t.Helper()
	code, stdout, stderr := runCheck(t, dir)
	if code != 1 {
		t.Fatalf("exit code %d, want 1; stdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	for _, s := range says {
		if !strings.Contains(stderr, s) {
			t.Errorf("stderr doesn't say %q:\n%s", s, stderr)
		}
	}
}

func TestDefinitions(t *testing.T) {
	tests := []struct {
		name, definition string
		refused          bool
	}{
		{"plain", "kind: terraform\nname: jobs\n", true},
		{"not the first line", "# Jobs\nname: jobs\nkind: terraform\n", true},
		{"no newline at the end", "name: jobs\nkind: terraform", true},
		{"double quotes", "kind: \"terraform\"\n", true},
		{"single quotes", "kind: 'terraform'\n", true},
		{"quoted key", "\"kind\": terraform\n", true},
		{"spaces", "kind  :   terraform  \n", true},
		{"tab", "kind:\tterraform\n", true},
		{"comment after it", "kind: terraform # for now\n", true},
		{"CRLF", "kind: terraform\r\nname: jobs\r\n", true},
		{"CRLF and a comment", "kind: terraform # for now\r\n", true},
		{"flow", "{kind: terraform, name: jobs}\n", true},
		{"flow, not first", "{name: jobs, kind: terraform}\n", true},
		{"flow, after quotes", "{name: \"jobs\", kind: terraform}\n", true},
		{"flow, as JSON", `{"name":"jobs","kind":"terraform"}`, true},

		{"another kind", fine, false},
		{"comment", "# kind: terraform\nkind: lambda\n", false},
		{"nested", "kind: lambda\nvariables:\n  kind: terraform\n", false},
		{"nested in flow", "{kind: lambda, variables: {a: b, kind: terraform}}\n", false},
		{"description", "kind: lambda\ndescription: \"not kind: terraform\"\n", false},
		{"description in a block", "kind: lambda\ndescription: |\n  kind: terraform\n", false},
		{"description in flow", "{kind: lambda, description: \"so, kind: terraform, no\"}\n", false},
		{"longer kind", "kind: terraform-something\n", false},
		{"longer key", "mankind: terraform\n", false},
		{"no space before the hash", "kind: terraform#1\n", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := repo(t, map[string]string{"rdk/jobs.yaml": tt.definition, generatedFile: noModules})
			if tt.refused {
				wantFail(t, dir, "rdk/jobs.yaml", "kind: terraform", "rdk change")
			} else {
				wantPass(t, dir)
			}
		})
	}
}

func TestDeploymentFilesAreNotDefinitions(t *testing.T) {
	wantPass(t, repo(t, map[string]string{
		"rdk/config.yaml":                       "kind: config\n",
		"rdk/deployments/github.com/me/it.yaml": "kind: terraform\n",
		generatedFile:                           noModules,
	}))
}

func TestGenerated(t *testing.T) {
	tests := []struct {
		name, generated string
		says            []string // nothing if it passes
	}{
		{"no modules", noModules, nil},
		{"rdk's own module", `{"module": {"api": {"source": "./modules/lambda"}}}`, nil},
		{
			"our own module",
			`{"module": {"api": {"source": "./modules/lambda"}, "jobs": {"source": "../../terraform/jobs"}}}`,
			[]string{generatedFile, "jobs", "kind: terraform", "rdk change"},
		},
		{"not JSON", "{", []string{generatedFile}},
		{"empty", "", []string{generatedFile}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// An escape that YAML reads as terraform, and grep doesn't.
			dir := repo(t, map[string]string{
				"rdk/jobs.yaml": "kind: \"terra\\x66orm\"\n",
				generatedFile:   tt.generated,
			})
			if tt.says == nil {
				wantPass(t, dir)
			} else {
				wantFail(t, dir, tt.says...)
			}
		})
	}
}

func TestTypesOfMessage(t *testing.T) {
	for name, tc := range map[string]struct {
		file, content string
		refused       bool
	}{
		"a string in Go":           {"internal/a/a.go", "if kind == \"email\" {\n", true},
		"a part of a path":         {"handlers/a/a.go", "get(\"/sys/v1/types/email/manifest\")\n", true},
		"a part of a key":          {"internal/a/a.go", "key := \"ADDR#email#\" + value\n", true},
		"a package":                {"cmd/a/a.go", "import \"example/internal/email\"\n", true},
		"a value in YAML":          {"api/openapi.yaml", "type:\n  const: email\n", true},
		"one of a list in YAML":    {"api/openapi.yaml", "enum: [madeup, email]\n", true},
		"a line of a list in YAML": {"api/openapi.yaml", "enum:\n  - email\n", true},
		"a value in JSON":          {"internal/a/a.json", "{\"type\": \"email\"}\n", true},
		"rows in a definition":     {"rdk/a.yaml", "rows: [\"ADDR#email#*\"]\n", true},

		"a kind of address, in another comment": {"internal/a/a.go", "x := \"email\" // an address's kind\n", true},
		"a type after the comment":              {"internal/a/a.go", "/* // not a type of message: an address's kind */ x := \"email\"\n", true},

		"a kind of address":         {"internal/a/a.go", "const Email = \"email\" // not a type of message: an address's kind\n", false},
		"a kind of address in YAML": {"api/openapi.yaml", "enum: [email] # not a type of message: an address's kind\n", false},

		"a comment in Go":    {"internal/a/a.go", "// Such as an email, or a note\n", false},
		"a longer name":      {"internal/a/a.go", "x := \"emails\"\n", false},
		"a word in a text":   {"internal/a/a.go", "x := \"send an email to\"\n", false},
		"a comment in YAML":  {"rdk/a.yaml", "# types: email\nkind: lambda\n", false},
		"a word in JSON":     {"internal/a/a.json", "{\"en\": \"An email\"}\n", false},
		"a word in YAML":     {"rdk/a.yaml", "description: Reads email and more\n", false},
		"not core's code":    {"spikes/a/a.go", "x := \"email\"\n", false},
		"made-up in a test":  {"internal/a/a_test.go", "x := \"madeup\"\n", false},
		"a file of its kind": {"internal/a/notes.go", "package note\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := repo(t, map[string]string{"rdk/test.yaml": fine, generatedFile: noModules, tc.file: tc.content})
			if tc.refused {
				wantFail(t, dir, tc.file, "names a type of message")
			} else {
				wantPass(t, dir)
			}
		})
	}
}

func TestReportsEverything(t *testing.T) {
	wantFail(t, repo(t, map[string]string{
		"rdk/config.yaml": "kind: config\n",
		"rdk/jobs.yaml":   "kind: terraform\n",
		"rdk/page.yaml":   "{kind: terraform}\n",
		generatedFile: `{"module": {"alerts": {"source": "../../terraform/alerts"},
			"nightly": {"source": "../../terraform/nightly"}}}`,
	}), "rdk/jobs.yaml", "rdk/page.yaml", "alerts", "nightly")
}

func TestMissingFiles(t *testing.T) {
	t.Run("nothing generated", func(t *testing.T) {
		wantFail(t, repo(t, map[string]string{"rdk/test.yaml": fine}), generatedFile)
	})
	t.Run("no definitions", func(t *testing.T) {
		wantFail(t, repo(t, map[string]string{generatedFile: noModules}), "rdk/*.yaml")
	})
}

func TestMissingJq(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	grep, err := exec.LookPath("grep")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	for name, path := range map[string]string{"bash": bash, "grep": grep} {
		if err := os.Symlink(path, filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	dir := repo(t, map[string]string{"rdk/test.yaml": fine, generatedFile: noModules})
	code, _, stderr := runCheck(t, dir, "PATH="+bin)
	if code != 1 || !strings.Contains(stderr, "jq") {
		t.Fatalf("exit code %d, want 1 and a message about jq; stderr:\n%s", code, stderr)
	}
}

func TestThisRepository(t *testing.T) {
	wantPass(t, "..")
}
