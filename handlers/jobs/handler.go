// Package jobs does what nobody waits for, for one account at a time.
package jobs

import (
	"context"
	"fmt"
	"os"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/listeners"
)

// Handler is the code behind the jobs function. It has no credentials: each message gets its own, with the limit in
// rdk/jobs.yaml.
type Handler struct {
	table     string                            // the name of core's table
	listeners func(aws.Config) commit.Listeners // those that hear of the changes of a message, with its credentials
}

// New runs once per cold start. It refuses to start without the names of the table and the live updates.
func New(context.Context) (*Handler, error) {
	h := &Handler{listeners: listeners.New}
	var host, channels string // where changes are sent, which rdk's own code reads again
	for name, value := range map[string]*string{"MAIN_TABLE_NAME": &h.table, "LIVE_HOST": &host, "LIVE_CHANNELS": &channels} {
		if *value = os.Getenv(name); *value == "" {
			return nil, fmt.Errorf("%s is not set", name)
		}
	}
	return h, nil
}
