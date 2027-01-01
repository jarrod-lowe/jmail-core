package reset

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/internal/reset/fakestores"
	"github.com/jarrod-lowe/jmail-core/internal/vectortest"
)

const issuer = "https://login.madeup.example/pool#1"

// TestKind has every kind of row in "Keys" of DATA-MODEL.md, and some that only look like one.
func TestKind(t *testing.T) {
	for _, tc := range []struct{ pk, sk, want string }{
		{"LOGIN#" + issuer + "#sub", "META", kept},
		{"LOGIN#" + issuer + "#sub", "ACCT#madeup1", kept},
		{"LOGIN#iam#role", "ACCT#madeup1", kept},
		{"USER#u1", "META", kept},
		{"USER#u1", "ACCT#madeup1", kept},
		{"USER#u1", "LOGIN#" + issuer + "#sub", kept},
		{"ACCTS", "madeup1", kept},
		{"ADDR#madeup#a@madeup.example", "META", kept},
		{"ADDR#madeup#a#b#META@madeup.example", "META", kept},
		{"ADDR#madeup#*@madeup.example", "META", kept},
		{"DIRLOG", "META", kept},
		{"DIRLOG", "000000000001", kept},
		{"A#madeup1#STATE", "META", kept},
		{"A#madeup1#OWN", "madeup#a#b@madeup.example", kept},

		{"USER#u1", "APP#web#theme", "settings of apps"},
		{"INVITE#0a1b", "META", "invitations"},
		{"MODULES", "madeup", "registered types and plugins"},
		{"A#madeup1#STATE", "USAGE", "totals of bytes stored"},
		{"A#madeup1#STATE", "SET#madeup", "settings of types"},
		{"A#madeup1#STATE", "LIMIT#search#1798588800#0a1b", "counts for limits"},
		{"A#madeup1#LOG", "01a", "commits in the log"},
		{"A#madeup1#LABELS", "META", "labels"},
		{"A#madeup1#LABELS", "lb_mfrggzdfmztwq2lknnwg23tpob", "labels"},
		{"A#madeup1#DEV", "d1", "devices"},
		{"A#madeup1#RULES", "META", "rules"},
		{"A#madeup1#RULES", "r1", "rules"},
		{"A#madeup1#CONTACTS", "META", "contacts"},
		{"A#madeup1#CONTACTS", "ct_mfrggzdfmztwq2lknnwg23tpob", "contacts"},
		{"A#madeup1#CA#madeup#a#b@madeup.example", "META", "addresses of contacts"},
		{"A#madeup1#DUE", "at#001767052800000#t1", "timers"},
		{"A#madeup1#MONTH#inbox", "2026-12", "months of lists"},
		{"A#madeup1#VEC", "2026-12-30", "days of vectors"},
		{"A#madeup1#WAITING", "m1", "messages in no thread yet"},
		{"A#madeup1#ACTION", "a1", "actions"},
		{"A#madeup1#IDEM", "k1", "repeated requests"},
		{"A#madeup1#PREP", "m1", "promised uploads"},
		{"A#madeup1#PURGE", "1#t1", "deletions under way"},
		{"A#madeup1#AI", "2026-12", "months of AI use"},
		{"A#madeup1#T#t1", "META", "threads"},
		{"A#madeup1#T#t1", "M#000001767052800#m1", "messages in threads"},
		{"A#madeup1#M#m1", "META", "messages"},
		{"A#madeup1#M#m1", "INDEX", "notes of what is indexed"},
		{"A#madeup1#L#inbox", "000001767052800#t1", "threads in lists"},
		{"A#madeup1#K#madeup#0a1b", "META", "thread keys"},
		{"A#madeup1#TAG#order#0a1b", "META", "tags"},
		{"A#madeup1#AD#madeup#a#b@madeup.example", "000001767052800#m1", "messages by address"},
		{"A#madeup1#GONE#m1", "META", "marks of purged messages"},
		{"A#madeup1#P#p1", "META", "people"},
		{"A#madeup1#PA#madeup#a@madeup.example", "META", "addresses of people"},
		{"A#madeup1#PL#l1", "p1", "people with labels"},
		{"A#madeup1#PF", "sam#p1", "words to find people by"},

		{"LOGINS#x", "META", other},
		{"LOGIN", "META", other},
		{"LOGIN#" + issuer + "#sub", "META2", other},
		{"LOGIN#" + issuer + "#sub", "ACCT", other},
		{"LOGIN#" + issuer + "#sub", "NEW#madeup1", other},
		{"USERS#u1", "META", other},
		{"USER#u1", "NEW#x", other},
		{"ACCTS2", "madeup1", other},
		{"ACCTS#x", "madeup1", other},
		{"accts", "madeup1", other},
		{"ADDR#madeup#a@madeup.example", "META#2", other},
		{"ADDRS#madeup#a", "META", other},
		{"DIRLOG2", "META", other},
		{"MODULES2", "madeup", other},
		{"A#a#STATE2", "META", other},
		{"A#a#STATE#x", "META", other},
		{"A#a#STATE", "META2", other},
		{"A#a#STATE", "NEW", other},
		{"A#a#STATE", "LIMIT", other},
		{"A#a#OWN2", "madeup#a", other},
		{"A#a#OWN#x", "madeup#a", other},
		{"A#a#x#STATE", "META", other},
		{"A#a#x#OWN", "madeup#a", other},
		{"A##STATE", "META", other},
		{"A#Mixed#STATE", "META", other},
		{"A#a#STATE\n", "META", other},
		{"B#a#STATE", "META", other},
		{"x\nA#a#STATE", "META", other},
		{"A#a", "META", other},
		{"A#a#NEW", "META", other},
		{"A#a#T", "META", other},
		{"FUTURE", "x", other},
	} {
		if got := kind(tc.pk, tc.sk); got != tc.want {
			t.Errorf("%q, %q is %q, not %q", tc.pk, tc.sk, got, tc.want)
		}
	}
}

func stores(fake *fakestores.Stores) Stores {
	s := New(fake.Config(), "jmail-core-test-main", "files", "jmail-core-test-search")
	s.Rest = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	return s
}

// filled has two rows that are kept, thirty that aren't, a file with an old version, one that was deleted, and one more,
// and three indexes.
func filled(t *testing.T) *fakestores.Stores {
	t.Helper()
	fake := fakestores.New(t)
	fake.AddRow("ACCTS", "madeup1")
	fake.AddRow("ADDR#madeup#a#b@madeup.example", "META")
	for i := range 29 {
		fake.AddRow(fmt.Sprintf("A#madeup1#T#t%d", i), "META")
	}
	fake.AddRow("NEW#a@madeup.example", "x")
	fake.AddFile("mail/madeup1/m1/raw")
	fake.AddFile("mail/madeup1/m1/raw")
	fake.AddFile("mail/madeup1/m2/raw")
	fake.AddMarker("mail/madeup1/m2/raw")
	fake.AddFile("purges/madeup1/m3")
	for _, name := range []string{"madeup1-v1", "madeup2-v1", "x"} {
		fake.Vectors.Make(name, nil)
	}
	return fake
}

func TestCountOnlyCounts(t *testing.T) {
	fake := filled(t)
	found, err := stores(fake).Count(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if found.Rows["threads"] != 29 || found.Rows[other] != 1 || len(found.Rows) != 2 || found.Kept != 2 ||
		found.Files != 2 || found.OldVersions != 2 || found.Markers != 1 || found.Indexes != 3 {
		t.Errorf("it found %+v", found)
	}
	if len(fake.Rows()) != 32 || fake.Versions() != 5 || fake.Asked("BatchWriteItem")+fake.Asked("DeleteObjects")+fake.Vectors.Asked("DeleteIndex") > 0 {
		t.Error("it removed something")
	}
}

func onlyKept(t *testing.T, fake *fakestores.Stores) {
	t.Helper()
	rows := fake.Rows()
	if len(rows) != 2 || rows[0].PK != "ACCTS" || !strings.HasPrefix(rows[1].PK, "ADDR#") {
		t.Errorf("the rows are %v", rows)
	}
	if n := fake.Versions(); n > 0 {
		t.Errorf("%d versions are left", n)
	}
	if names := fake.Vectors.Names(); len(names) > 0 {
		t.Errorf("the indexes %q are left", names)
	}
}

func TestRemove(t *testing.T) {
	fake := filled(t)
	found, err := stores(fake).Remove(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	onlyKept(t, fake)
	if found.RowCount() != 30 || found.VersionCount() != 5 || found.Indexes != 3 {
		t.Errorf("it removed %+v", found)
	}
	again, err := stores(fake).Remove(t.Context())
	if err != nil || !again.Nothing() {
		t.Errorf("a second run removed %+v, with the error %v", again, err)
	}
}

func TestWhatArrivesMeanwhileGoesToo(t *testing.T) {
	fake := filled(t)
	scans := 0
	fake.Before = func(operation string) {
		// Each is behind the place that the pass has reached, so only the next one finds it.
		if operation == "Scan" {
			if scans++; scans == 5 || scans == 18 {
				fake.AddRow("A#madeup1#LOG", fmt.Sprint(scans))
				fake.AddFile("mail/madeup1/a/raw")
			}
		}
	}
	found, err := stores(fake).Remove(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	onlyKept(t, fake)
	if found.RowCount() != 32 || found.VersionCount() != 7 {
		t.Errorf("it removed %+v", found)
	}
}

// An event that was waiting makes an index again, and only the next pass finds it.
func TestAnIndexThatComesBack(t *testing.T) {
	fake := filled(t)
	fake.Vectors.Before = func(r vectortest.Request) {
		if r.Operation == "DeleteIndex" && r.Index() == "x" {
			fake.Vectors.Make("madeup1-v1", nil)
		}
	}
	found, err := stores(fake).Remove(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	onlyKept(t, fake)
	if found.Indexes != 4 {
		t.Errorf("it removed %d indexes", found.Indexes)
	}
	for _, r := range fake.Vectors.Requests() {
		if r.Body["vectorBucketName"] != "jmail-core-test-search" {
			t.Errorf("it asked about the bucket %v", r.Body["vectorBucketName"])
		}
	}
}

func TestSomethingThatKeepsWriting(t *testing.T) {
	fake := filled(t)
	n := 0
	fake.Before = func(operation string) {
		if operation == "ListObjectVersions" {
			n++
			fake.AddRow("A#madeup1#LOG", fmt.Sprint(n))
		}
	}
	if _, err := stores(fake).Remove(t.Context()); !errors.Is(err, ErrStillArriving) {
		t.Errorf("the error is %v", err)
	}
	fake.Before = nil
	if _, err := stores(fake).Remove(t.Context()); err != nil {
		t.Errorf("running it again gives %v", err)
	}
	onlyKept(t, fake)
}

func TestRowsThatDynamoDBLeaves(t *testing.T) {
	fake := filled(t)
	fake.Unprocessed = 3
	found, err := stores(fake).Remove(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	onlyKept(t, fake)
	if found.RowCount() != 30 {
		t.Errorf("it counts %d rows", found.RowCount())
	}

	fake = filled(t)
	fake.Unprocessed = 1000
	if _, err := stores(fake).Remove(t.Context()); !errors.Is(err, errUnprocessed) {
		t.Errorf("the error is %v", err)
	}
	if asked := fake.Asked("BatchWriteItem"); asked != tries {
		t.Errorf("it asked %d times", asked)
	}
}

func TestAFileThatS3Refuses(t *testing.T) {
	fake := filled(t)
	fake.Refusal = "AccessDenied"
	_, err := stores(fake).Remove(t.Context())
	if err == nil || !strings.Contains(err.Error(), "AccessDenied") || strings.Contains(err.Error(), "madeup1") {
		t.Errorf("the error is %v", err)
	}
	if fake.Asked("DeleteObjects") != 1 {
		t.Error("it went on")
	}
}

func TestStoppingAndRunningAgain(t *testing.T) {
	fake := filled(t)
	ctx, stop := context.WithCancel(t.Context())
	fake.Before = func(operation string) {
		if operation == "BatchWriteItem" {
			stop()
		}
	}
	if _, err := stores(fake).Remove(ctx); err == nil {
		t.Error("there is no error")
	}
	fake.Before = nil
	if _, err := stores(fake).Remove(t.Context()); err != nil {
		t.Fatal(err)
	}
	onlyKept(t, fake)
}
