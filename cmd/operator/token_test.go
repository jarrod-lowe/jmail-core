package main

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jarrod-lowe/jmail-core/internal/testlogin/fakelogin"
)

func TestTestToken(t *testing.T) {
	world := fakelogin.New(t)
	o := outside{connect: func(context.Context, string) (aws.Config, error) { return world.Config(), nil }, testLogin: world.Login}
	var out strings.Builder
	if err := run(t.Context(), []string{"test-token", "-env", "test"}, &out, o); err != nil {
		t.Fatal(err)
	}
	if out.String() != fakelogin.Token {
		t.Error("it doesn't write the token and nothing else")
	}

	for _, env := range []string{"", "prod"} {
		if run(t.Context(), []string{"test-token", "-env", env}, &out, o) == nil {
			t.Errorf("%q: there is no error", env)
		}
	}
	device, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0) // as a terminal is one
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = device.Close() }()
	if run(t.Context(), []string{"test-token", "-env", "test"}, device, o) == nil {
		t.Error("it writes the token to a device")
	}
	if world.Made() != 1 || world.Left() != 0 {
		t.Errorf("it made %d secrets, and left %d", world.Made(), world.Left())
	}
}
