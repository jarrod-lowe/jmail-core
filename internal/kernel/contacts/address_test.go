package contacts

import (
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/jmail-core/contract"
)

// These are the cases of TestNormalAddress in jmail-email, as the two have to agree.
func TestNormalEmail(t *testing.T) {
	for _, tc := range []struct{ in, want string }{ // no want means that it isn't an address
		{"alice@example.com", "alice@example.com"},
		{"Alice+Tag@EXAMPLE.com", "alice+tag@example.com"},
		{"a@bücher.example", "a@xn--bcher-kva.example"},
		{"a@BÜCHER.example", "a@xn--bcher-kva.example"},
		{"a@xn--bcher-kva.example", "a@xn--bcher-kva.example"},
		{"a@straße.example", "a@xn--strae-oqa.example"},
		{"a@my_host.example", "a@my_host.example"},
		{"a@r1---x.example", "a@r1---x.example"},
		{"a@xn--a.example", "a@xn--a.example"},
		{"a@foo\uff20bar.example", "a@foo\uff20bar.example"}, // the ASCII form of this one has a second @
		{"a@[192.0.2.1]", "a@[192.0.2.1]"},
		{"a@[IPv6:2001:DB8::1]", "a@[ipv6:2001:db8::1]"},
		{"JOSÉ@example.com", "josé@example.com"},
		{"\u212a@example.com", "\u212a@example.com"}, // Kelvin, which would become k
		{"\u0130@example.com", "\u0130@example.com"}, // dotted I, which would become i
		{"a..b.@example.com", "a..b.@example.com"},
		{`"alice"@example.com`, "alice@example.com"},
		{`"A b"@example.com`, `"a b"@example.com`},
		{`"a\"\b"@example.com`, `"a\"b"@example.com`},
		{`"a@b"@example.com`, `"a@b"@example.com`},
		{"", ""},
		{"alice", ""},
		{"@example.com", ""},
		{"alice@", ""},
		{`""@example.com`, ""},
		{`"a"b"@example.com`, ""},
		{"a@b@example.com", ""},
		{"a b@example.com", ""},
		{"a@exam ple.com", ""},
		{"a@example.com>", ""},
		{"a@[[]", ""},
		{"a\x00@example.com", ""},
		{"a\xff@example.com", ""},
		{"Alice <alice@example.com>", ""},
	} {
		got, ok := normalEmail(tc.in)
		if got != tc.want || ok != (tc.want != "") {
			t.Errorf("%q is %q, %t, not %q", tc.in, got, ok, tc.want)
		}
		if again, _ := normalEmail(got); again != got {
			t.Errorf("%q becomes %q, so it isn't stable", got, again)
		}
	}
}

func TestNormal(t *testing.T) {
	label := strings.Repeat("a", 60) + "."
	for given, want := range map[string]string{
		"Alice@Shop.example": "alice@shop.example",
		"@Shop.Example":      "@shop.example",
		"@bücher.example":    "@xn--bcher-kva.example",
		"@my_host.example":   "@my_host.example",
		// Strangers share these, and it isn't up to core to say so.
		"@gmail.com": "@gmail.com", "@co.nz": "@co.nz", "@xyz": "@xyz",
		"@" + strings.Repeat(label, 4) + "a.example":  "@" + strings.Repeat(label, 4) + "a.example", // 253 bytes
		"@" + strings.Repeat(label, 4) + "aa.example": "",
		strings.Repeat("a", 241) + "@shop.example":    strings.Repeat("a", 241) + "@shop.example", // 254
		strings.Repeat("a", 242) + "@shop.example":    "",
		strings.Repeat("é", 120) + "aa@shop.example":  "", // as bytes count
		"@":                     "",
		"@shop..example":        "",
		"@.shop.example":        "",
		"@shop.example.":        "",
		"@shop .example":        "",
		"@a@shop.example":       "",
		"@[192.0.2.1]":          "",
		"@192.0.2.1":            "",
		"@foo\uff20bar.example": "",
		"shop.example":          "",
		"*@shop.example":        "*@shop.example", // which is an address, and nothing more
	} {
		got, ok := Normal(contract.Address{Kind: Email, Value: given})
		if got.Value != want || ok != (want != "") || ok && got.Kind != Email {
			t.Errorf("%q is %q, %t", given, got.Value, ok)
		}
	}
	if _, ok := Normal(contract.Address{Kind: "madeup", Value: "a@shop.example"}); ok {
		t.Error("a contact can have an address of another kind")
	}
}

func TestMatches(t *testing.T) {
	long := strings.Repeat("a", 1000) + "@shop.example"
	for value, want := range map[string][]string{
		"a@mail.shop.example":     {"a@mail.shop.example", "@mail.shop.example", "@shop.example", "@example"},
		"a@evil-shop.example":     {"a@evil-shop.example", "@evil-shop.example", "@example"},
		`"b@x.example"@y.example`: {`"b@x.example"@y.example`, "@y.example", "@example"},
		"@mail.shop.example":      {"@mail.shop.example", "@shop.example", "@example"},
		"a@localhost":             {"a@localhost", "@localhost"},
		long:                      {"@shop.example", "@example"}, // no contact has it, and DynamoDB may refuse the key

		// These have no domain, so only the address itself can match.
		"a@[192.0.2.1]": {"a@[192.0.2.1]"}, "a@192.0.2.1": {"a@192.0.2.1"}, "a@shop.example.": {"a@shop.example."},
		"a": nil, "": nil,
	} {
		var got []string
		for _, m := range matches(contract.Address{Kind: Email, Value: value}) {
			got = append(got, m.Value)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%.40q matches %q, not %q", value, got, want)
		}
	}
	if got := matches(contract.Address{Kind: "madeup", Value: "a@shop.example"}); got != nil {
		t.Errorf("an address of another kind matches %q", got)
	}
}

// However deep a name is, its own domain and the shortest ones above it can match, which are those that people have as
// contacts.
func TestADomainOfVeryManyParts(t *testing.T) {
	parts := append(slices.Repeat([]string{"a"}, 118), "shop", "example") // 120 in all
	domain := strings.Join(parts, ".")
	got := matches(contract.Address{Kind: Email, Value: "ana@" + domain})
	want := []string{"ana@" + domain, "@" + domain}
	for above := 10; above > 0; above-- {
		want = append(want, "@"+strings.Join(parts[120-above:], "."))
	}
	values := make([]string, len(got))
	for i, m := range got {
		values[i] = m.Value
	}
	if !slices.Equal(values, want) {
		t.Errorf("it matches %q, not %q", values, want)
	}
	if all := matches(contract.Address{Kind: Email, Value: "ana@" + strings.Join(parts[109:], ".")}); len(all) != 12 {
		t.Errorf("one with 11 parts matches %d, and nothing is to be left out of it", len(all))
	}
}
