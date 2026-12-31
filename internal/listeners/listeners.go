// Package listeners tells the clients that listen to an account which of its threads changed. It joins the kernel to the
// live updates that rdk makes, so that the kernel needn't know of those.
package listeners

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/live-updates/live"
)

// New makes the listeners for a call, with its credentials. AWS can't hold those to one account's channel, so it is the
// caller that has to name the right account. That it can't send is an error of the first message, and not of this, so
// that it never gets in the way of a change.
func New(config aws.Config) commit.Listeners { return sender{config} }

type sender struct{ config aws.Config }

func (s sender) Changed(ctx context.Context, account string, threads []string) error {
	client, err := live.NewFromConfig(s.config)
	if err != nil {
		return err
	}
	if threads == nil {
		threads = []string{} // nil would be sent as null, and clients expect a list
	}
	return client.SendChanges(ctx, account, live.Changes{Threads: threads})
}

// Channel is the whole name of an account's channel, for a client to listen to. channels is what rdk's LIVE_CHANNELS says.
func Channel(channels, account string) string { return channels + "/changes/" + account }
