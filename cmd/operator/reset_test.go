package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/internal/madeup/madeuptype"
	"github.com/jarrod-lowe/jmail-core/internal/reset/fakestores"
	"github.com/jarrod-lowe/jmail-core/typekit"
	"github.com/jarrod-lowe/jmail-core/typekit/fakecore"
)

const madeUpBucket = "jmail-core-test-files-madeup"

// resetWorld has one row that is kept, three that aren't, a file with an old version, and an index, with what the operator types.
func resetWorld(t *testing.T, typed string) (*fakestores.Stores, outside) {
	t.Helper()
	fake, _, o := resetWorldWithCore(t, typed)
	return fake, o
}

// resetWorldWithCore gives core too. Nobody owns an address in it.
func resetWorldWithCore(t *testing.T, typed string) (*fakestores.Stores, *fakecore.Core, outside) {
	t.Helper()
	core := fakecore.New(t)
	fake := fakestores.New(t)
	fake.AddRow("ADDR#madeup#secret@madeup.example", "META")
	fake.AddRow("A#secret1#M#secret2", "META")
	fake.AddRow("A#secret1#AD#madeup#secret@madeup.example", "1#secret2")
	fake.AddRow("SECRET#secret@madeup.example", "secret")
	fake.AddFile("mail/secret1/secret2/raw")
	fake.AddFile("mail/secret1/secret2/raw")
	fake.Vectors.Make("secret1-v1", nil)
	return fake, core, outside{
		connect: func(context.Context, string) (aws.Config, error) { return fake.Config(), nil },
		bucket:  func(string) (string, error) { return madeUpBucket, nil },
		typeClient: func(context.Context, aws.Config, string) (*typekit.Client, error) {
			return typekit.New(core.URL, madeuptype.Sample, core.Config())
		},
		in: strings.NewReader(typed),
	}
}

func resetArgs(env, dryRun string) []string {
	return []string{"reset", "-env", env, "-dry-run", dryRun}
}

func says(t *testing.T, out string, wanted ...string) {
	t.Helper()
	for _, want := range wanted {
		if !strings.Contains(out, want) {
			t.Errorf("it doesn't say %q: %s", want, out)
		}
	}
	if strings.Contains(strings.ToLower(out), "secret") {
		t.Errorf("it shows an account, an address or a name: %s", out)
	}
}

func TestReset(t *testing.T) {
	for _, dryRun := range []string{"", "0", "false"} {
		fake, o := resetWorld(t, "test\n")
		var out strings.Builder
		if err := run(t.Context(), resetArgs("test", dryRun), &out, o); err != nil {
			t.Fatal(err)
		}
		says(t, out.String(), "1  messages\n", "1  messages by address\n", "1  other\n", "1  files\n", "1  old versions of files\n", "1  search indexes\n", "1 search indexes.",
			"Rows that stay: 1", "Type test", "3 rows", "2 versions of files", "registers again by itself", "make sample ENV=test", "no account yet")
		if len(fake.Rows()) != 1 || fake.Versions() != 0 || len(fake.Vectors.Names()) != 0 {
			t.Errorf("%d rows, %d versions and %d indexes are left", len(fake.Rows()), fake.Versions(), len(fake.Vectors.Names()))
		}
		if buckets := fake.Buckets(); len(buckets) != 1 || !buckets[madeUpBucket] {
			t.Errorf("the buckets are %v", buckets)
		}

		out.Reset()
		if err := run(t.Context(), resetArgs("test", dryRun), &out, o); err != nil {
			t.Fatal(err)
		}
		says(t, out.String(), "nothing to remove")
		if strings.Contains(out.String(), "Type") {
			t.Error("a second run asks, with nothing to remove")
		}
	}
}

// ownBrowserAddress makes the account of the browser tests, as far as storing their message goes.
func ownBrowserAddress(core *fakecore.Core) {
	core.Claim(madeup.BrowserAccount, contract.Address{Kind: madeup.AddressKind, Value: madeup.BrowserAddress})
}

func TestResetStoresTheBrowserMail(t *testing.T) {
	fake, core, o := resetWorldWithCore(t, "test\n")
	ownBrowserAddress(core)
	fake.Before = func(string) {
		if len(core.Messages()) > 0 {
			t.Error("it was stored before the reset was over")
		}
	}
	var out strings.Builder
	if err := run(t.Context(), resetArgs("test", ""), &out, o); err != nil {
		t.Fatal(err)
	}
	says(t, out.String(), "message is stored again")
	if messages := core.Messages(); len(messages) != 1 || messages[0].Envelope.Title != madeup.BrowserSubject {
		t.Errorf("the messages are %+v", messages)
	}
}

func TestResetWithoutItsWordOrDryStoresNothing(t *testing.T) {
	for typed, dryRun := range map[string]string{"test\n": "1", "no\n": ""} {
		_, core, o := resetWorldWithCore(t, typed)
		ownBrowserAddress(core)
		_ = run(t.Context(), resetArgs("test", dryRun), &strings.Builder{}, o)
		if len(core.Messages()) != 0 || core.Requests(typekit.CallResolve) != 0 {
			t.Errorf("%q, %q: it asked core", typed, dryRun)
		}
	}
}

// The reset is over by then, and the operator has to know both.
func TestResetSaysThatTheBrowserMailIsMissing(t *testing.T) {
	fake, core, o := resetWorldWithCore(t, "test\n")
	ownBrowserAddress(core)
	core.Fail(typekit.CallCommit, http.StatusForbidden)
	var out strings.Builder
	err := run(t.Context(), resetArgs("test", ""), &out, o)
	if err == nil {
		t.Fatal("there is no error")
	}
	says(t, out.String(), "Removed: 3 rows")
	says(t, explain(err), "the reset worked", "is missing", "next deployment puts it back")
	if len(fake.Rows()) != 1 {
		t.Error("the reset didn't work")
	}

	_, o = resetWorld(t, "test\n")
	o.typeClient = func(context.Context, aws.Config, string) (*typekit.Client, error) {
		return nil, errors.New("no address")
	}
	if err := run(t.Context(), resetArgs("test", ""), &strings.Builder{}, o); err == nil {
		t.Error("there is no error without core's address")
	}
}

func untouched(t *testing.T, fake *fakestores.Stores) {
	t.Helper()
	if len(fake.Rows()) != 4 || fake.Versions() != 2 || len(fake.Vectors.Names()) != 1 || fake.Asked("BatchWriteItem")+fake.Asked("DeleteObjects") > 0 {
		t.Error("it removed something")
	}
}

func TestADryRunOnlyCounts(t *testing.T) {
	for _, dryRun := range []string{"1", "true"} {
		fake, o := resetWorld(t, "test\n")
		var out strings.Builder
		if err := run(t.Context(), resetArgs("test", dryRun), &out, o); err != nil {
			t.Fatal(err)
		}
		says(t, out.String(), "1  messages\n", "dry run")
		if strings.Contains(out.String(), "Type") {
			t.Error("it asks")
		}
		untouched(t, fake)
	}
}

func TestResetNeedsTheWord(t *testing.T) {
	for _, typed := range []string{"", "\n", "test", "y\n", "yes\n", "Test\n", " test\n", "test \n", "tests\n", "\ntest\n"} {
		fake, o := resetWorld(t, typed)
		var out strings.Builder
		if err := run(t.Context(), resetArgs("test", ""), &out, o); err == nil {
			t.Errorf("%q: there is no error", typed)
		}
		untouched(t, fake)
	}
}

func TestResetCanBeStoppedWhileItAsks(t *testing.T) {
	fake, o := resetWorld(t, "")
	typing, keyboard := io.Pipe() // nobody types
	defer func() { _ = keyboard.Close() }()
	o.in = typing
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	asks := writerFunc(func(p []byte) (int, error) {
		if strings.Contains(string(p), "Type") {
			stop()
		}
		return len(p), nil
	})
	if err := run(ctx, resetArgs("test", ""), asks, o); err == nil {
		t.Error("there is no error")
	}
	untouched(t, fake)
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func TestResetRefusesBeforeAWSIsAsked(t *testing.T) {
	for name, args := range map[string][]string{
		"no environment":      resetArgs("", ""),
		"prod":                resetArgs("prod", ""),
		"a dry run of prod":   resetArgs("prod", "1"),
		"another":             resetArgs("Test", ""),
		"DRY_RUN=yes":         resetArgs("test", "yes"),
		"DRY_RUN=TRUE":        resetArgs("test", "TRUE"),
		"DRY_RUN=2":           resetArgs("test", "2"),
		"DRY_RUN with spaces": resetArgs("test", " 1"),
		"DRY_RUN=ture":        resetArgs("test", "ture"),
		"something more":      {"reset", "-env", "test", "please", "-dry-run", "1"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := run(t.Context(), args, &strings.Builder{}, noLogin(t)); err == nil {
				t.Error("there is no error")
			}
		})
	}
}

func TestResetErrorsShowNothingPrivate(t *testing.T) {
	fake, o := resetWorld(t, "test\n")
	fake.Refusal = "AccessDenied"
	err := run(t.Context(), resetArgs("test", ""), &strings.Builder{}, o)
	if err == nil {
		t.Fatal("there is no error")
	}
	says(t, explain(err), "AccessDenied")

	// One that is stopped says so, and doesn't blame AWS_PROFILE.
	fake, o = resetWorld(t, "test\n")
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	fake.Before = func(operation string) {
		if operation == "DeleteObjects" {
			stop()
		}
	}
	err = run(ctx, resetArgs("test", ""), &strings.Builder{}, o)
	if err == nil {
		t.Fatal("there is no error")
	}
	says(t, explain(err), "carries on")
}

func TestFilesBucket(t *testing.T) {
	t.Chdir("../..") // where make runs it
	name, err := filesBucket("test")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^jmail-core-test-files-\d{12}-[a-z]+-[a-z]+-\d-an$`).MatchString(name) {
		t.Error("that isn't its name") // which has the AWS account in it
	}
	if _, err := filesBucket("nowhere"); err == nil {
		t.Error("another environment has a name")
	}
}

func TestFilesBucketWithoutAName(t *testing.T) {
	for name, tc := range map[string]struct{ names, account string }{
		"no names":              {`{}`, "1"},
		"an empty one":          {`{"names":{"files":{"name":""}}}`, "1"},
		"another placeholder":   {`{"names":{"files":{"name":"files-{account}-{suffix}"}}}`, "1"},
		"no account to fill in": {`{"names":{"files":{"name":"files-{account}"}}}`, ""},
		"not JSON":              {`{`, "1"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			write(t, deployment, `{"environments":{"test":{"account":"`+tc.account+`","region":"r"}}}`)
			write(t, "rdk-managed/terraform/environments/test.tfvars.json", tc.names)
			if _, err := filesBucket("test"); err == nil {
				t.Error("there is no error")
			}
		})
	}
}

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(path[:strings.LastIndex(path, "/")], 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}
