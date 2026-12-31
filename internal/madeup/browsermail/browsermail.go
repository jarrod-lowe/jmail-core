// Package browsermail has the one message of the made-up account that the browser tests of a client open, and stores it.
// The tests after a deployment and make reset both use it, so that they can't store different ones.
package browsermail

import (
	"context"
	"time"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/internal/madeup/madeuptype"
	"github.com/jarrod-lowe/jmail-core/typekit"
)

const html = "<h1>Tea</h1><p>" + madeup.BrowserText + "</p>"

// message is always the same delivery of the same message, so core stores it once, and a repeat changes nothing.
func message() typekit.Message {
	const text = "Tea\n\n" + madeup.BrowserText
	return typekit.Message{
		Envelope: contract.Envelope{
			DedupeKey: "browser-tests", DeliveryID: "browser-tests", Direction: contract.DirectionIn,
			SortAt:         time.Date(2026, time.December, 31, 0, 0, 0, 0, time.UTC),
			SenderVerified: contract.VerifiedYes, SenderKind: contract.SenderPerson,
			Title: madeup.BrowserSubject, Preview: madeup.BrowserText,
			Participants: []contract.Participant{
				{
					Role: contract.RoleFrom, Name: madeup.UserName,
					Address: contract.Address{Kind: madeup.AddressKind, Value: "sam@madeup.example"},
				},
				{Role: contract.RoleTo, Address: address},
			},
			DeliveredTo: []string{address.Value},
			Variables:   map[string]any{contract.VariableSuspect: false},
		},
		Content: contract.Content{
			Display: contract.Display{Text: text, HTML: html},
			Text:    contract.Text{Subject: madeup.BrowserSubject, Body: text, Full: text},
		},
		Files: []typekit.File{
			{ID: "raw", Role: contract.FileRaw, MediaType: "text/plain", Charset: "utf-8", Data: []byte(text)},
		},
	}
}

var address = contract.Address{Kind: madeup.AddressKind, Value: madeup.BrowserAddress}

// Store registers the client's type, which must be madeuptype.Sample, and stores the message. It isn't ok if the account
// isn't there, as PUT /sys/v1/checks/browser-rows makes that. Then it stores nothing.
func Store(ctx context.Context, client *typekit.Client) (stored typekit.Stored, ok bool, err error) {
	owner, found, err := client.Resolve(ctx, []contract.Address{address})
	if err != nil || !found || owner != madeup.BrowserAccount {
		return typekit.Stored{}, false, err
	}
	if err := client.Register(ctx, madeuptype.Manifest(madeuptype.Sample)); err != nil {
		return typekit.Stored{}, false, err
	}
	stored, err = client.Store(ctx, madeup.BrowserAccount, message())
	return stored, err == nil, err
}
