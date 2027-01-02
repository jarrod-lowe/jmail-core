// Package madeuptype has the manifests of made-up types of message, for tests and make sample. It isn't in package
// madeup, so that a function that uses only that one doesn't get all that contract needs to check a manifest.
package madeuptype

import "github.com/jarrod-lowe/jmail-core/contract"

// Sample is the made-up type of make sample, of the test of typekit and of package browsermail.
const Sample = "sample"

// Note is a made-up type that a person can create, and that only their account sees.
const Note = "sampleNote"

// Manifest is that of a made-up type with this name. Whoever registers one in AWS has to use this, as its audience can
// never change there. Only Sample and Note have a form to create one.
func Manifest(name string) contract.Manifest {
	switch name {
	case Sample:
		return withForm(plain(name))
	case Note:
		return note()
	}
	return plain(name)
}

func plain(name string) contract.Manifest {
	return contract.Manifest{
		Type: name, ContractVersion: contract.Version, Icon: contract.IconMessage, Tone: contract.TonePlain,
		Audience: contract.AudienceParticipants, AddressKinds: []string{"madeup"}, Summarise: false,
		Words: map[string]map[string]string{"en": {
			contract.PhraseName:  "Made up",
			contract.PhraseCount: "{count, plural, one {# made-up message} other {# made-up messages}}",
		}},
	}
}
