package searchindex

import (
	"reflect"
	"strings"
	"testing"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/vectortest"
)

func TestTexts(t *testing.T) {
	for name, c := range map[string]struct {
		from contract.Participant
		want string
	}{
		"all":        {who(contract.RoleFrom, "Ann Sample", "ann#1"), "Ann Sample (ann#1)"},
		"no name":    {who(contract.RoleFrom, "", "ann"), "ann"},
		"to someone": {who(contract.RoleTo, "Ann Sample", "ann"), ""},
	} {
		m := message()
		m.Participants = []contract.Participant{c.from}
		for _, language := range []string{"en", "mi"} {
			fake, _ := put(t, language, m, 3)
			got, err := searcher(fake, language).Texts(t.Context(), []string{"gone", "m1"})
			want := map[string]string{"m1": "Subject: Invoice INV-00042\nFrom: " + c.want + "\nDate: 2026-12-30\n\nSee Budget.xlsx <now> & pay.\n> quoted"}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("%s, %s: it gives %q, with the error %v", name, language, got, err)
			}
		}
	}
}

func TestTextsThatCanNotBeRead(t *testing.T) {
	fake, _ := put(t, "en", message(), 1)
	fake.Refuse = func(vectortest.Request) string { return "AccessDeniedException" }
	if got, err := searcher(fake, "en").Texts(t.Context(), []string{"m1"}); err == nil ||
		!strings.Contains(err.Error(), "AccessDeniedException") || strings.Contains(err.Error(), "secret") {
		t.Errorf("it gives %q, with the error %v", got, err)
	}
}
