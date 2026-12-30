// The command jmail logs a person in to jmail, and out:
//
//	jmail login
//	jmail logout
//
// The login itself happens on Cognito's pages, in the browser. The command keeps only the refresh token, in the
// computer's own password store. It never prints a token, or what Cognito or AWS says when something fails, beyond
// the name of the error and what Cognito tells the browser.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/smithy-go"
)

const usage = `usage:
  jmail login [-env <environment>] [-refresh-addresses]
  jmail logout [-env <environment>]

The environment is test, unless you name another. The first login asks AWS where the login pages are, with
AWS_PROFILE, and saves that. -refresh-addresses asks again.`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	context.AfterFunc(ctx, stop) // a second Ctrl-C stops at once
	err := run(ctx, os.Args[1:], os.Stdout, outside{
		passwords:  systemPasswords{},
		aws:        awsLogin,
		configDir:  os.UserConfigDir,
		transport:  http.DefaultTransport,
		listen:     func() ([]net.Listener, error) { return listenLocal(localPort) },
		open:       openBrowser,
		loginLimit: 5 * time.Minute,
		doneWait:   15 * time.Second,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", explain(err))
		os.Exit(1)
	}
}

// explain gives only the name of an error from AWS.
func explain(err error) string {
	if e, ok := errors.AsType[smithy.APIError](err); ok {
		return "AWS answered " + e.ErrorCode() + ": is AWS_PROFILE set to a login that may read jmail's addresses?"
	}
	if _, ok := errors.AsType[*smithy.OperationError](err); ok {
		return "AWS could not be asked: is AWS_PROFILE set, and its login current?"
	}
	return err.Error()
}

// outside is what the command uses of the computer and the network. Tests put their own there.
type outside struct {
	passwords  passwords
	aws        func(context.Context) (aws.Config, error)
	configDir  func() (string, error)
	transport  http.RoundTripper // to Cognito
	listen     func() ([]net.Listener, error)
	open       func(link string) error
	loginLimit time.Duration // for the person to log in
	doneWait   time.Duration // for the browser to log out of Cognito after that
}

// The name becomes part of a path and of the names of parameters.
var envName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

func run(ctx context.Context, args []string, out io.Writer, o outside) error {
	if len(args) == 0 || args[0] != "login" && args[0] != "logout" {
		return errors.New(usage)
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	env := flags.String("env", "test", "the environment")
	refresh := false
	if args[0] == "login" {
		flags.BoolVar(&refresh, "refresh-addresses", false, "ask AWS again where the login pages are")
	}
	if err := flags.Parse(args[1:]); errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(out, usage)
		return nil
	} else if err != nil {
		return fmt.Errorf("%w\n%s", err, usage)
	}
	if flags.NArg() > 0 {
		return errors.New(usage)
	}
	if !envName.MatchString(*env) {
		return errors.New("-env must be the name of an environment, such as test")
	}
	if args[0] == "login" {
		return o.login(ctx, *env, refresh, out)
	}
	return o.logout(ctx, *env, out)
}

// region is where jmail is. The command runs from any folder, so it can't read that from rdk's files.
const region = "ap-southeast-2"

// awsLogin uses the person's own AWS login. Only the search for the addresses needs it.
func awsLogin(ctx context.Context) (aws.Config, error) {
	cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(region))
	if err != nil {
		return aws.Config{}, errors.New("the AWS settings can't be read: is AWS_PROFILE one that there is?")
	}
	return cfg, nil
}

// openBrowser asks the computer to open a link.
func openBrowser(link string) error {
	program := "xdg-open"
	if runtime.GOOS == "darwin" {
		program = "open"
	}
	opener := exec.Command(program, link) //nolint:gosec,noctx // our own link to the login page, and the browser outlives us
	if err := opener.Start(); err != nil {
		return err
	}
	go func() { _ = opener.Wait() }() // it may last as long as the browser does
	return nil
}

// printable makes text from outside safe to print: nothing that a terminal obeys, and not too long.
func printable(text string) string {
	text = strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, text)
	if runes := []rune(text); len(runes) > 200 {
		return string(runes[:200]) + "..."
	}
	return text
}
