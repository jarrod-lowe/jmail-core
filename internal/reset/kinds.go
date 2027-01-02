package reset

import (
	"regexp"
	"strings"
)

// kept is the kind of the rows that a reset leaves. The others say, in fixed words, what a row is, so that nothing
// printed has an account, an address or a name in it.
const (
	kept  = "kept"
	other = "other"
)

// keys is a kind of row. A part that ends with # is how the key starts, and an empty one is any key.
type keys struct{ pk, sk, kind string }

// These are "Keys" in DATA-MODEL.md. Only what is marked as kept here stays, so a new kind of row goes until it is added.
var (
	directoryRows = []keys{
		{"LOGIN#", "META", kept},
		{"LOGIN#", "ACCT#", kept},
		{"USER#", "META", kept},
		{"USER#", "ACCT#", kept},
		{"USER#", "LOGIN#", kept},
		{"ACCTS", "", kept},
		{"ADDR#", "META", kept},
		{"DIRLOG", "", kept},
		{"USER#", "APP#", "settings of apps"},
		{"INVITE#", "", "invitations"},
		{"MODULES", "", "registered types and plugins"},
	}
	accountRows = []keys{ // after A#<acct>#
		{"STATE", "META", kept},
		{"OWN", "", kept},
		{"STATE", "USAGE", "totals of bytes stored"},
		{"STATE", "SET#", "settings of types"},
		{"STATE", "LIMIT#", "counts for limits"},
		{"LOG", "", "commits in the log"},
		{"LABELS", "", "labels"},
		{"DEV", "", "devices"},
		{"RULES", "", "rules"},
		{"CONTACTS", "", "contacts"},
		{"CA#", "", "addresses of contacts"},
		{"DUE", "", "timers"},
		{"MONTH#", "", "months of lists"},
		{"VEC", "", "days of vectors"},
		{"WAITING", "", "messages in no thread yet"},
		{"ACTION", "", "actions"},
		{"IDEM", "", "repeated requests"},
		{"PREP", "", "promised uploads"},
		{"PURGE", "", "deletions under way"},
		{"AI", "", "months of AI use"},
		{"T#", "META", "threads"},
		{"T#", "M#", "messages in threads"},
		{"M#", "META", "messages"},
		{"M#", "INDEX", "notes of what is indexed"},
		{"L#", "", "threads in lists"},
		{"K#", "", "thread keys"},
		{"TAG#", "", "tags"},
		{"AD#", "", "messages by address"},
		{"GONE#", "", "marks of purged messages"},
		{"P#", "", "people"},
		{"PA#", "", "addresses of people"},
		{"PL#", "", "people with labels"},
		{"PF", "", "words to find people by"},
	}
)

var accountID = regexp.MustCompile(`^[a-z0-9]+$`)

// kind says what a row is, and whether it is kept. An issuer and an address can have a # in them, so it never takes a
// key apart after its start.
func kind(pk, sk string) string {
	known := directoryRows
	if rest, ok := strings.CutPrefix(pk, "A#"); ok {
		account, name, _ := strings.Cut(rest, "#")
		if !accountID.MatchString(account) {
			return other
		}
		known, pk = accountRows, name
	}
	for _, k := range known {
		if fits(k.pk, pk) && (k.sk == "" || fits(k.sk, sk)) {
			return k.kind
		}
	}
	return other
}

func fits(pattern, key string) bool {
	if strings.HasSuffix(pattern, "#") {
		return strings.HasPrefix(key, pattern)
	}
	return key == pattern
}
