package maylisten

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/channels/may-listen"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/may-listen/limits"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/live"
)

// member is a caller with these accounts.
type member []string

func (m member) Accounts() []string { return m }

func (m member) OwnAccounts(context.Context, string) (aws.Config, error) {
	panic("the check needs no credentials")
}

func TestOnlyTheCallersOwnAccounts(t *testing.T) {
	h, err := New(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		caller  limits.Limits
		account string
		want    live.Answer
	}{
		"their only one":       {member{"a1"}, "a1", live.Allow},
		"one of two":           {member{"a1", "a2"}, "a2", live.Allow},
		"somebody else's":      {member{"a1"}, "a2", live.Refuse},
		"one that starts like": {member{"a1"}, "a", live.Refuse},
		"in capital letters":   {member{"a1"}, "A1", live.Refuse},
		"no account":           {member{}, "a1", live.Refuse},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := h.Changes(t.Context(), live.Listener[channels.ChangesChannel]{Channel: channels.ChangesChannel{Account: tc.account}}, tc.caller)
			if err != nil || got != tc.want {
				t.Errorf("the answer is %v, with the error %v", got, err)
			}
		})
	}
}
