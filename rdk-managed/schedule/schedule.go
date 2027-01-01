// Package schedule is the managed half of a function that schedules start. It calls the method of the
// schedule whose time it is. rdk copies this package, byte for byte, into rdk-managed/ on every apply, so
// edits made there are lost; it is also a real package in rdk's own module so that it is compiled and unit
// tested here.
//
// One rule holds in it: a run that was not done for certain has to look like a failure to Lambda, which then
// tries it again, and counts it for the function's alarm. So it returns every error as it is, and lets a panic
// go on.
package schedule

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

// ErrNotImplemented is what a method returns that is not written yet, so that the run fails.
var ErrNotImplemented = errors.New("not implemented")

// Run is one run of a schedule, as the user's method gets it.
type Run struct {
	// DueAt is when the run was due, in UTC. It starts up to a minute after that, and later if AWS has to try
	// again. It is the same each time that the same run is tried, or comes twice.
	DueAt time.Time
}

// Start is what AWS gives the function. rdk's module for the schedule writes it.
type Start struct {
	// Schedule is the name of the definition.
	Schedule string    `json:"schedule"`
	DueAt    time.Time `json:"due_at"`
}

// Done is what the function answers. Nobody reads it.
type Done struct{}

// Method is the user's method for one schedule.
type Method func(ctx context.Context, run Run) error

// Dispatcher calls the method for each run.
type Dispatcher struct {
	methods map[string]Method
}

// New is for the generated code, which has a method for each schedule, by the definition's name.
func New(methods map[string]Method) (*Dispatcher, error) {
	if len(methods) == 0 {
		return nil, errors.New("schedule: there is no schedule")
	}
	for name, method := range methods {
		if method == nil {
			return nil, fmt.Errorf("schedule: %q has no method", name)
		}
	}
	return &Dispatcher{methods}, nil
}

// Handle runs one schedule.
func (d *Dispatcher) Handle(ctx context.Context, start Start) (Done, error) {
	method, ok := d.methods[start.Schedule]
	switch {
	case start.Schedule == "":
		return Done{}, errors.New("the input names no schedule: only a schedule can start this function")
	case !ok: // for a moment, while a deployment takes a schedule away
		return Done{}, fmt.Errorf("this function has no method for the schedule %q", start.Schedule)
	case start.DueAt.IsZero():
		return Done{}, fmt.Errorf("the input for the schedule %q does not say when it was due", start.Schedule)
	}
	slog.InfoContext(ctx, "the schedule starts the function", "schedule", start.Schedule, "due_at", start.DueAt)
	return Done{}, method(ctx, Run{DueAt: start.DueAt.UTC()})
}
