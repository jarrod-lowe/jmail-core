package contacts

import (
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jarrod-lowe/jmail-core/contract"
	"golang.org/x/net/idna"
)

// Email is the only kind of address that a contact can have so far.
const Email = "email" // not a type of message: an address's kind

const (
	// LongestAddress is the most bytes in an address, as the standard for email says (RFC 5321).
	LongestAddress = 254
	longestDomain  = 253  // in DNS
	longestIDN     = 1024 // that is converted, as the time that takes grows with the square
	mostAbove      = 10   // domains above an address's own, as each is a read
)

// Normal gives an address as it is stored and looked for. A whole domain is written as @shop.example. ok is false if it isn't
// correctly written. It doesn't ask who owns the domain, or whether strangers share it: what a match is worth is up to the
// rules.
func Normal(given contract.Address) (normal contract.Address, ok bool) {
	if given.Kind != Email {
		return contract.Address{}, false
	}
	var value string
	if strings.HasPrefix(given.Value, "@") {
		value, ok = normalEmail("a" + given.Value)
		value = strings.TrimPrefix(value, "a")
		ok = ok && isDomain(value[1:])
	} else {
		value, ok = normalEmail(given.Value)
	}
	if !ok || len(value) > LongestAddress {
		return contract.Address{}, false
	}
	return contract.Address{Kind: Email, Value: value}, true
}

// matches are what a contact can have for an address to be its own, the closest first: the address, its domain, and the
// domains above that. If those are very many, it is only the shortest, so @shop.example is always one. The address is as its type
// gives it, so in its normal form, and it can also be a domain.
func matches(a contract.Address) []contract.Address {
	if a.Kind != Email {
		return nil
	}
	var found []contract.Address
	at := strings.LastIndexByte(a.Value, '@')
	if at > 0 && len(a.Value) <= LongestAddress { // no contact has a longer one, and a key can't be much longer
		found = append(found, a)
	}
	domain := a.Value[at+1:]
	if at < 0 || !isDomain(domain) {
		return found
	}
	above := strings.Count(domain, ".")
	for i := 0; i <= above; i++ {
		if i == 0 || above-i < mostAbove {
			found = append(found, contract.Address{Kind: a.Kind, Value: "@" + domain})
		}
		_, domain, _ = strings.Cut(domain, ".")
	}
	return found
}

// isDomain says whether this can be a name in DNS. It isn't the address of a machine.
func isDomain(name string) bool {
	_, err := netip.ParseAddr(name)
	return err != nil && len(name) <= longestDomain && !strings.HasPrefix(name, "[") &&
		!slices.Contains(strings.Split(name, "."), "") && !strings.ContainsFunc(name, notASCII)
}

// special is what the part before the @ may have only in quotes, and a domain not at all.
const special = "\"(),:;<>@[\\]"

var (
	quotedLocal = regexp.MustCompile(`^"((?:[^"\\]|\\.)+)"$`)
	escaped     = regexp.MustCompile(`\\(.)`)
	quote       = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

	// domains accepts what is used, such as underscores, and not only what the standards allow.
	domains = idna.New(idna.MapForLookup(), idna.Transitional(false), idna.StrictDomainName(false), idna.CheckHyphens(false))
)

// normalEmail gives the one form in which an email address is stored and compared: in lower case, with an internationalised
// domain in ASCII, and with quotes only if it needs them. A +tag stays. ok is false if it isn't a local part, an @ and a
// domain.
//
// It has to agree with NormalAddress of the repository jmail-email, which gives core the addresses in its messages. So if one
// changes, so does the other, and the tests of both have the same cases.
func normalEmail(address string) (normal string, ok bool) {
	at := strings.LastIndexByte(address, '@')
	if at < 0 || !utf8.ValidString(address) || strings.ContainsFunc(address, unicode.IsControl) {
		return "", false
	}
	local, domain := lower(address[:at]), lower(address[at+1:])

	if match := quotedLocal.FindStringSubmatch(local); match != nil {
		local = escaped.ReplaceAllString(match[1], "$1")
		if hasSpecial(local) {
			local = `"` + quote.Replace(local) + `"`
		}
	} else if local == "" || hasSpecial(local) {
		return "", false
	}

	if literal, isLiteral := strings.CutPrefix(domain, "["); isLiteral {
		literal, closed := strings.CutSuffix(literal, "]")
		if !closed || hasSpecial(strings.ReplaceAll(literal, ":", "")) {
			return "", false
		}
		return local + "@" + domain, true
	}
	if domain == "" || hasSpecial(domain) {
		return "", false
	}
	if len(domain) <= longestIDN {
		if ascii, err := domains.ToASCII(domain); err == nil && ascii != "" && !hasSpecial(ascii) {
			domain = ascii
		}
	}
	return local + "@" + domain, true
}

func hasSpecial(s string) bool {
	return strings.ContainsAny(s, special) || strings.ContainsFunc(s, unicode.IsSpace)
}

// lower is strings.ToLower, but no other character becomes an ASCII one, such as the Kelvin sign a k. That would make one
// person's address into another's.
func lower(s string) string {
	return strings.Map(func(r rune) rune {
		if l := unicode.ToLower(r); notASCII(l) || !notASCII(r) {
			return l
		}
		return r
	}, s)
}

func notASCII(r rune) bool { return r > unicode.MaxASCII }
