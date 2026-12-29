// Package vuln is a deliberately bad example: it calls a function that is known to be
// vulnerable (GO-2021-0113 and GO-2022-1059) in the old version that go.mod asks for.
package vuln

import "golang.org/x/text/language"

// Preferred returns the languages that an Accept-Language header asks for.
func Preferred(header string) ([]language.Tag, error) {
	tags, _, err := language.ParseAcceptLanguage(header)
	return tags, err
}
