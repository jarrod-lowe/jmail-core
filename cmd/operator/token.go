package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"

	"github.com/jarrod-lowe/jmail-core/internal/testlogin"
)

// testToken writes a token of the test login, and nothing else, for a program that reads it. It is no use to a person,
// so it isn't shown to one.
func testToken(ctx context.Context, args []string, out io.Writer, o outside) error {
	flags := flag.NewFlagSet("test-token", flag.ContinueOnError)
	env := flags.String("env", "", "the environment, which can only be test")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *env != testlogin.Env {
		return errors.New("the environment can only be test")
	}
	if screen(out) {
		return errors.New("this would show a login token on the screen: it is only for tools/cold-start")
	}
	cfg, err := o.connect(ctx, *env)
	if err != nil {
		return err
	}
	token, err := o.testLogin(cfg).Token(ctx)
	if err != nil {
		return err
	}
	_, err = io.WriteString(out, token)
	return err
}

// screen says whether this is a terminal. It also says so of other devices, which nothing here writes to.
func screen(out io.Writer) bool {
	file, ok := out.(*os.File)
	if !ok {
		return false
	}
	info, err := file.Stat()
	return err != nil || info.Mode()&os.ModeCharDevice != 0
}
