package maylisten

import (
	"context"
	"slices"

	"github.com/jarrod-lowe/jmail-core/rdk-managed/channels/may-listen"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/may-listen/limits"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/live"
)

// Changes lets someone listen to the changes of an account only if it is one of their own. rdk has read which those are, from
// the rows of their login. The answer holds until their connection ends, 24 hours at most.
func (h *Handler) Changes(_ context.Context, l live.Listener[channels.ChangesChannel], caller limits.Limits) (live.Answer, error) {
	if slices.Contains(caller.Accounts(), l.Channel.Account) {
		return live.Allow, nil
	}
	return live.Refuse, nil
}
