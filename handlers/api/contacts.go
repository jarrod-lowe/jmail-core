package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/contacts"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/httpapi"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// changeContacts makes a change to the contacts of the account, and gives the contact that it was about.
func (h *Handler) changeContacts(
	ctx context.Context, account string, login httpapi.Login, caller limits.Limits, change func(*contacts.Changer) (contacts.Contact, error),
) (api.Contact, error) {
	config, user, err := h.changing(ctx, account, login, caller)
	if err != nil {
		return api.Contact{}, err
	}
	changed, err := change(contacts.New(dynamodb.NewFromConfig(config), h.table, account, user.ID, h.listeners(config)))
	if err != nil {
		return api.Contact{}, err
	}
	return showContact(changed), nil
}

func showContact(c contacts.Contact) api.Contact {
	shown := api.Contact{Id: api.ContactId(c.ID), Addresses: make([]api.ContactAddress, len(c.Addresses)), Labels: make([]api.LabelId, len(c.Labels))}
	if c.Name != "" {
		shown.Name = new(api.ContactName(c.Name))
	}
	for i, a := range c.Addresses {
		shown.Addresses[i] = api.ContactAddress{Kind: api.ContactAddressKind(a.Kind), Value: a.Value}
	}
	for i, id := range c.Labels {
		shown.Labels[i] = api.LabelId(id)
	}
	return shown
}

// wantedAddresses are the addresses that a client sent, or nil if it sent none.
func wantedAddresses(sent api.WantedContactAddresses) []contract.Address {
	if sent == nil {
		return nil
	}
	wanted := make([]contract.Address, len(sent))
	for i, a := range sent {
		wanted[i] = contract.Address{Kind: string(a.Kind), Value: a.Value}
	}
	return wanted
}

// wantedLabels are the labels that a client sent, or nil if it sent no list. An empty list isn't nil, as it takes them all off.
func wantedLabels(sent api.WantedContactLabels) []string {
	if sent == nil {
		return nil
	}
	wanted := make([]string, len(sent))
	for i, id := range sent {
		wanted[i] = string(id)
	}
	return wanted
}

// contactProblem is the answer to a change of a contact that failed for a reason that the client can do something about. For
// any other the status is 0.
func contactProblem(err error) (status int, body api.Error) {
	var fields []api.ErrorField
	if refused, ok := errors.AsType[*contacts.Refused](err); ok {
		for _, m := range refused.Mistakes {
			fields = append(fields, api.ErrorField{In: api.ErrorFieldInBody, Name: m.At, Why: &m.Why})
		}
		return http.StatusBadRequest, invalid(fields)
	}
	if taken, ok := errors.AsType[*contacts.Taken](err); ok {
		for _, by := range taken.By {
			fields = append(fields, api.ErrorField{
				In: api.ErrorFieldInBody, Name: fmt.Sprintf("/addresses/%d", by.Address), Why: new("taken"), Contact: new(api.ContactId(by.Contact)),
			})
		}
		return http.StatusConflict, conflict(fields...)
	}
	switch {
	case errors.Is(err, contacts.ErrNone):
		return http.StatusNotFound, notFound()
	case errors.Is(err, contacts.ErrTooMany):
		return http.StatusConflict, api.Error{Error: api.ErrorError{Kind: api.ErrorErrorKindOverQuota}}
	}
	return labelProblem(err) // the others are the same for both
}
