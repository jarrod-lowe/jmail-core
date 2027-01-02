package madeuptype

import "github.com/jarrod-lowe/jmail-core/contract"

// withForm adds a form that sends, with every field that there is.
func withForm(m contract.Manifest) contract.Manifest {
	const kind = "madeup"
	kinds := []string{kind}
	m.Compose = &contract.Compose{
		Finish: contract.FinishSend, Attachments: true,
		Fields: []contract.Field{
			{Field: contract.FieldTo, Kind: contract.KindOfAddresses, Required: true, MaxItems: 50, AddressKinds: kinds},
			{Field: contract.FieldCc, Kind: contract.KindOfAddresses, MaxItems: 50, AddressKinds: kinds},
			{Field: contract.FieldBcc, Kind: contract.KindOfAddresses, MaxItems: 50, AddressKinds: kinds},
			{Field: contract.FieldSubject, Kind: contract.KindOfLine, MaxLength: 200},
			{Field: contract.FieldText, Kind: contract.KindOfText, Formats: []contract.Format{contract.FormatPlain, contract.FormatHTML}},
		},
		AddressFormats: map[string]string{kind: "idn-email"},
	}
	words := m.Words["en"]
	words[contract.PhraseCreate], words[contract.PhraseFinish] = "Write a made-up message", "Send made-up message"
	words[contract.PhraseAddressKind(kind)] = "Made-up address"
	return m
}

// note is a type that core saves, with only a text.
func note() contract.Manifest {
	return contract.Manifest{
		Type: Note, ContractVersion: contract.Version, Icon: contract.IconMessage, Tone: contract.TonePrivate,
		Audience: contract.AudienceAccount, Summarise: false,
		Compose: &contract.Compose{Finish: contract.FinishSave, Fields: []contract.Field{{
			Field: contract.FieldText, Kind: contract.KindOfText, Required: true, MaxLength: 10_000,
			Formats: []contract.Format{contract.FormatPlain},
		}}},
		Words: map[string]map[string]string{"en": {
			contract.PhraseName:                      "Made-up note",
			contract.PhraseCount:                     "{count, plural, one {# made-up note} other {# made-up notes}}",
			contract.PhraseCreate:                    "Write a made-up note",
			contract.PhraseFinish:                    "Save made-up note",
			contract.PhraseField(contract.FieldText): "What the note says",
		}},
	}
}
