// Package tools_test tests the tools that people run by hand.
package tools_test

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	deployment = "../rdk-managed/deployments/github.com/jarrod-lowe/jmail-core.json"
	secret     = "made-up-secret" // the token that the stubs in testdata/bin give starts like this
	asItWas    = "512\nAs it was\n"
)

// call is a line that tools/cold-start writes for each call.
func call(memory, round int, id string) string {
	return `{"kind":"call","memoryMB":` + strconv.Itoa(memory) + `,"round":` + strconv.Itoa(round) +
		`,"requestId":"` + id + `","status":200,"clientMs":900,"clientConnectedMs":300}` + "\n"
}

// access is a line of the API's log.
func access(id, second, latency string) string {
	return `{"time":"29/Dec/2026:09:00:` + second + ` +0000","requestId":"` + id + `","status":"200","responseLatency":"` +
		latency + `","caller":"made-up-caller","sourceIp":"192.0.2.1"}`
}

// report is a line of the function's log. A warm call has no init.
func report(second string, memory int, init, duration string) string {
	if init != "" {
		init = `"initDurationMs":` + init + `,`
	}
	return `{"time":"2026-12-29T09:00:` + second + `.250Z","type":"platform.report","record":{"requestId":"other","metrics":{` + init +
		`"durationMs":` + duration + `,"memorySizeMB":` + strconv.Itoa(memory) + `,"maxMemoryUsedMB":80},"tracing":{"value":"Root=1-a;Parent=b;Sampled=1"}}}`
}

type result struct {
	Complete bool
	Raw      []map[string]any
	Table    string
}

// summarise runs tools/cold-start.jq as tools/cold-start does.
func summarise(t *testing.T, calls string, lines ...string) result {
	t.Helper()
	type event struct {
		Message string `json:"message"`
	}
	events := []event{{Message: "not JSON"}, {Message: `{"type":"platform.start"}`}}
	for _, line := range lines {
		events = append(events, event{Message: line})
	}
	in, err := json.Marshal(map[string]any{"events": events})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "calls")
	if err := os.WriteFile(file, []byte(calls), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat("cold-start.jq"); err != nil { // so that go test sees a change of it
		t.Fatal(err)
	}
	cmd := exec.Command("jq", "-n", "--slurpfile", "calls", file, "-f", "cold-start.jq")
	cmd.Stdin = strings.NewReader(string(in))
	var errOut strings.Builder
	cmd.Stderr = &errOut
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v: %s", err, errOut.String())
	}
	var r result
	if err := json.Unmarshal(out, &r); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "192.0.2.1") || strings.Contains(string(out), "made-up-caller") {
		t.Errorf("who called is in the output:\n%s", out)
	}
	return r
}

func wantRow(t *testing.T, r result, row string) {
	t.Helper()
	if !strings.Contains(r.Table, "\n"+row+"\n") {
		t.Errorf("want the row\n%s\nin\n%s", row, r.Table)
	}
}

func TestSummary(t *testing.T) {
	two := call(512, 1, "a") + call(512, 1, "b")

	t.Run("pass", func(t *testing.T) {
		r := summarise(t, two, access("a", "01", "600"), access("b", "01", "2999"), access("other", "01", "5000"),
			report("02", 512, "200.5", "100"), report("02", 512, "300.5", "120"))
		if !r.Complete || len(r.Raw) != 4 {
			t.Errorf("want 2 calls and 2 reports, complete: %+v", r)
		}
		wantRow(t, r, "| 512 | 1 | 2 of 2 | 1800 | 2999 | 251 | 110 | 80 | pass |")
	})
	t.Run("the mark itself fails", func(t *testing.T) {
		wantRow(t, summarise(t, two, access("a", "01", "600"), access("b", "01", "3000"),
			report("02", 512, "200", "100"), report("02", 512, "300", "120")),
			"| 512 | 1 | 2 of 2 | 1800 | 3000 | 250 | 110 | 80 | fail |")
	})
	t.Run("a warm call is no pass", func(t *testing.T) {
		r := summarise(t, two, access("a", "01", "600"), access("b", "01", "10"),
			report("02", 512, "200", "100"), report("02", 512, "", "5"))
		if !r.Complete {
			t.Error("every line is there, so it is complete")
		}
		wantRow(t, r, "| 512 | 1 | 1 of 2 | 305 | 600 | 200 | 53 | 80 | no result: 1 round not all cold |")
	})
	t.Run("a call of somebody else is no pass", func(t *testing.T) {
		wantRow(t, summarise(t, two, access("a", "01", "600"), access("b", "01", "600"),
			report("02", 512, "200", "100"), report("02", 512, "200", "100"), report("02", 512, "200", "100")),
			"| 512 | 1 | 3 of 2 | 600 | 600 | 200 | 100 | 80 | no result: 1 round with calls of others |")
	})
	t.Run("lines that are late", func(t *testing.T) {
		const row = "| no result: log lines are missing |"
		r := summarise(t, two, access("a", "01", "600"), report("02", 512, "200", "100"), report("02", 512, "200", "100"))
		if r.Complete || !strings.Contains(r.Table, row) {
			t.Errorf("a line of the API's log is missing: %+v", r)
		}
		r = summarise(t, two, access("a", "01", "600"), access("b", "01", "600"), report("02", 512, "200", "100"))
		if r.Complete || !strings.Contains(r.Table, row) {
			t.Errorf("a line of the function's log is missing: %+v", r)
		}
		if r = summarise(t, two); r.Complete || !strings.Contains(r.Table, row) {
			t.Errorf("every line is missing: %+v", r)
		}
	})
	t.Run("rounds and sizes", func(t *testing.T) {
		r := summarise(t, call(512, 1, "a")+call(1024, 1, "b")+call(512, 2, "c")+call(1024, 2, "d"),
			access("a", "10", "100"), access("b", "20", "200"), access("c", "30", "300"), access("d", "40", "400"),
			report("05", 512, "9", "9"), // before the first round, so not one of these
			report("21", 512, "10", "1"), report("21", 1024, "20", "1"), report("31", 512, "", "3"), report("41", 1024, "40", "3"))
		wantRow(t, r, "| 512 | 2 | 1 of 2 | 200 | 300 | 10 | 2 | 80 | no result: 1 round not all cold |")
		wantRow(t, r, "| 1024 | 2 | 2 of 2 | 300 | 400 | 30 | 2 | 80 | pass |")
		var rounds []string
		for _, line := range r.Raw {
			if line["kind"] == "report" {
				rounds = append(rounds, string(must(json.Marshal([]any{line["memoryMB"], line["round"], line["cold"], line["traced"]}))))
			}
		}
		if got, want := strings.Join(rounds, ""), "[512,1,true,true][1024,1,true,true][512,2,false,true][1024,2,true,true]"; got != want {
			t.Errorf("reports %s, want %s", got, want)
		}
	})
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}

// aws is a made-up AWS: the commands in testdata/bin, and the directory where they keep their state.
type aws struct {
	dir     string
	account string
	env     []string
}

func newAWS(t *testing.T, env ...string) aws {
	t.Helper()
	bin, err := filepath.Abs("testdata/bin")
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(deployment)
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		Environments map[string]struct{ Account string }
	}
	if err := json.Unmarshal(content, &d); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"cold-start", "cold-start.jq", "testdata/bin/aws", "testdata/bin/curl", "testdata/bin/date", "testdata/bin/go", "testdata/bin/sleep"} {
		if _, err := os.Stat(name); err != nil { // so that go test sees a change of it
			t.Fatal(err)
		}
	}
	a := aws{dir: t.TempDir(), account: d.Environments["test"].Account}
	a.write(t, "function", asItWas)
	a.write(t, "clock", "1798534800\n")
	a.env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "TMPDIR="+t.TempDir(), "STUB="+a.dir, "STUB_ACCOUNT="+a.account,
		"ENV=", "MEMORY=", "ROUNDS=")
	a.env = append(a.env, env...)
	return a
}

func (a aws) write(t *testing.T, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(a.dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// read gives a file of the state, or nothing if there is none.
func (a aws) read(t *testing.T, name string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(a.dir, name))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(content)
}

// run runs tools/cold-start. If there is a signal, it gets that while its calls are in progress.
func (a aws) run(t *testing.T, signal os.Signal) (code int, stdout, stderr string) {
	t.Helper()
	script, err := filepath.Abs("cold-start")
	if err != nil {
		t.Fatal(err)
	}
	var out, errOut strings.Builder
	cmd := exec.Command(script)
	cmd.Dir = t.TempDir()
	cmd.Env = a.env
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if signal != nil {
		for end := time.Now().Add(20 * time.Second); a.read(t, "hanging") == "" && time.Now().Before(end); {
			time.Sleep(20 * time.Millisecond)
		}
		if err := cmd.Process.Signal(signal); err != nil {
			t.Fatal(err)
		}
	}
	if err := cmd.Wait(); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Fatal(err)
		}
	}
	all := out.String() + errOut.String()
	for _, private := range []string{a.account, secret, "made-up-role", "made-up-api", "192.0.2.1", "arn:"} {
		if strings.Contains(all, private) {
			t.Errorf("%q is in the output:\n%s", private, strings.ReplaceAll(all, a.account, "(account)"))
		}
	}
	if args := a.read(t, "arguments"); strings.Contains(args, secret) {
		t.Errorf("the token is in the arguments of a command:\n%s", args)
	}
	return cmd.ProcessState.ExitCode(), out.String(), errOut.String()
}

func (a aws) wantAsItWas(t *testing.T) {
	t.Helper()
	if got := a.read(t, "function"); got != asItWas {
		t.Errorf("the function has %q, want %q", got, asItWas)
	}
}

func TestColdStart(t *testing.T) {
	a := newAWS(t, "MEMORY=512 1024", "ROUNDS=2")
	code, stdout, stderr := a.run(t, nil)
	if code != 0 {
		t.Fatalf("exit code %d:\n%s%s", code, stdout, stderr)
	}
	a.wantAsItWas(t)
	for _, row := range []string{
		"| 512 | 2 | 10 of 10 | 700 | 700 | 300 | 100 | 80 | pass |",
		"| 1024 | 2 | 10 of 10 | 700 | 700 | 300 | 100 | 80 | pass |",
	} {
		if !strings.Contains(stdout, row) {
			t.Errorf("want %q in\n%s", row, stdout)
		}
	}
	if got := a.read(t, "logins"); got != "login\n" {
		t.Errorf("it logged in %d times, not once", strings.Count(got, "\n"))
	}
	if got, want := a.read(t, "memories"), "512 1024 512 1024 512 "; got != want {
		t.Errorf("the memory was set to %q, want %q: each size in each round, and then as it was", got, want)
	}
	_, path, _ := strings.Cut(stderr, "Every call and report is in ")
	raw, err := os.ReadFile(strings.TrimSpace(path))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(raw), "\n"); got != 40 {
		t.Errorf("%d lines of results, want 20 calls and 20 reports", got)
	}
}

// A token works for 15 minutes, and a long run takes longer.
func TestLongRunsLogInAgain(t *testing.T) {
	a := newAWS(t, "ROUNDS=3", "STUB_SLOW=1")
	if code, stdout, stderr := a.run(t, nil); code != 0 {
		t.Fatalf("exit code %d:\n%s%s", code, stdout, stderr)
	}
	if got := strings.Count(a.read(t, "logins"), "\n"); got != 3 {
		t.Errorf("it logged in %d times, not 3", got)
	}
	a.wantAsItWas(t)
}

func TestDefaults(t *testing.T) {
	a := newAWS(t)
	if code, stdout, stderr := a.run(t, nil); code != 0 || !strings.Contains(stdout, "| 512 | 4 | 20 of 20 |") {
		t.Errorf("exit code %d, want 0 and 4 rounds with the memory that it has:\n%s%s", code, stdout, stderr)
	}
	a.wantAsItWas(t)
}

func TestRefuses(t *testing.T) {
	tests := []struct{ name, env, says string }{
		{"another environment", "ENV=prod", "ENV"},
		{"memory that is no number", "MEMORY=512 1x", "MEMORY"},
		{"too little memory", "MEMORY=64", "MEMORY"},
		{"no rounds", "ROUNDS=0", "ROUNDS"},
		{"another account", "STUB_ACCOUNT=000000000000", "another account"},
		{"no login", "STUB_FAIL=sts get-caller-identity", "ExpiredToken"},
		{"no login for tests", "STUB_NO_LOGIN=1", "no login token"},
		{"a token that would add to curl's settings", "STUB_TOKEN=made-up-secret\"\nurl = \"x", "is not one"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newAWS(t, tt.env)
			code, _, stderr := a.run(t, nil)
			if code != 1 || !strings.Contains(stderr, tt.says) {
				t.Errorf("exit code %d, want 1 and %q:\n%s", code, tt.says, stderr)
			}
			if a.read(t, "memories") != "" || a.read(t, "requests") != "" {
				t.Error("it changed or called something")
			}
		})
	}
	t.Run("a run that was killed", func(t *testing.T) {
		a := newAWS(t)
		a.write(t, "function", "1024\ncold-start: 1024 MB, round 1, 5\n")
		code, _, stderr := a.run(t, nil)
		if code != 1 || !strings.Contains(stderr, "earlier run") || a.read(t, "memories") != "" {
			t.Errorf("exit code %d, want 1 and no change:\n%s", code, stderr)
		}
	})
}

func TestPutsSettingsBack(t *testing.T) {
	tests := []struct {
		name, env string
		signal    os.Signal
		code      int
		says      string
	}{
		{"a call that fails", "STUB_STATUS=500", nil, 1, "500"},
		{"a call with no answer", "STUB_STATUS=000", nil, 1, "no answer"},
		{"a wait that fails", "STUB_FAIL=lambda wait", nil, 1, "lambda wait"},
		{"Ctrl-C", "STUB_HANG=1", syscall.SIGINT, 130, "put back"},
		{"told to stop", "STUB_HANG=1", syscall.SIGTERM, 143, "put back"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newAWS(t, "MEMORY=1024", tt.env)
			code, _, stderr := a.run(t, tt.signal)
			if code != tt.code || !strings.Contains(stderr, tt.says) {
				t.Errorf("exit code %d, want %d and %q:\n%s", code, tt.code, tt.says, stderr)
			}
			if !strings.HasPrefix(a.read(t, "memories"), "1024 ") {
				t.Error("it never changed the memory, so this tested nothing")
			}
			a.wantAsItWas(t)
		})
	}
	t.Run("and says so if it can't", func(t *testing.T) {
		a := newAWS(t, "MEMORY=1024", "STUB_BROKEN_RESTORE=1")
		code, _, stderr := a.run(t, nil)
		if code != 1 || !strings.Contains(stderr, "NOT PUT BACK") || !strings.Contains(stderr, "--memory-size 512") {
			t.Errorf("exit code %d, want 1 and how to put them back:\n%s", code, stderr)
		}
	})
}

func TestLogsThatNeverArrive(t *testing.T) {
	a := newAWS(t, "ROUNDS=1", "STUB_NO_LOGS=1")
	code, stdout, stderr := a.run(t, nil)
	if code != 1 || !strings.Contains(stdout, "log lines are missing") {
		t.Errorf("exit code %d, want 1 and no result:\n%s%s", code, stdout, stderr)
	}
	a.wantAsItWas(t)
}
