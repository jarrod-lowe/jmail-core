// The command operator does what only the operator may, with their own AWS login:
//
//	make create-user ENV=test NAME=<name> EMAIL=<the address they log in with>
//	make replace-login ENV=test DRY_RUN=1 EMAIL=<the address they log in with>
//	make claim-address ENV=test ACCOUNT=<account> KIND=<kind of address> ADDRESS=<address>
//	make sample ENV=test
//	make reset ENV=test DRY_RUN=1
//
// Its command test-token is for tools/cold-start. It never prints an address, or what AWS says when something fails, as
// the text can have the account and the role in it.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go"
	"github.com/jarrod-lowe/jmail-core/internal/addresses"
	"github.com/jarrod-lowe/jmail-core/internal/testlogin"
	"github.com/jarrod-lowe/jmail-core/typekit"
)

func main() {
	// So that a command that is stopped can still tidy up.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	err := run(ctx, os.Args[1:], os.Stdout, outside{login, testlogin.New, filesBucket, sampleClient, os.Stdin})
	stopped := ctx.Err() != nil
	stop()
	switch {
	case err == nil:
		return
	case stopped:
		fmt.Fprintln(os.Stderr, "stopped:", explain(err))
	default:
		fmt.Fprintln(os.Stderr, "error:", explain(err))
	}
	os.Exit(1)
}

// explain gives only the name of an error from AWS.
func explain(err error) string {
	if e, ok := errors.AsType[smithy.APIError](err); ok {
		return "AWS answered " + e.ErrorCode()
	}
	if _, ok := errors.AsType[*smithy.OperationError](err); ok {
		return "AWS could not be asked: is AWS_PROFILE set, and its login current?"
	}
	return err.Error()
}

// connector gives a config for the AWS account and the Region of an environment.
type connector func(ctx context.Context, env string) (aws.Config, error)

// outside is what a test replaces.
type outside struct {
	connect    connector
	testLogin  func(aws.Config) testlogin.Login
	bucket     func(env string) (string, error) // the name of the bucket for files
	typeClient func(ctx context.Context, cfg aws.Config, env string) (*typekit.Client, error)
	in         io.Reader // what the operator types
}

func run(ctx context.Context, args []string, out io.Writer, o outside) error {
	if len(args) > 0 {
		switch args[0] {
		case "create-user":
			return createUser(ctx, args[1:], out, o.connect)
		case "replace-login":
			return replaceLogin(ctx, args[1:], out, o)
		case "claim-address":
			return claimAddress(ctx, args[1:], out, o.connect)
		case "reset":
			return resetCore(ctx, args[1:], out, o)
		case "sample":
			return sample(ctx, args[1:], out, o)
		case "test-token":
			return testToken(ctx, args[1:], out, o)
		}
	}
	return errors.New("the commands are create-user, replace-login, claim-address, reset, sample and test-token")
}

func claimAddress(ctx context.Context, args []string, out io.Writer, connect connector) error {
	flags := flag.NewFlagSet("claim-address", flag.ContinueOnError)
	env := flags.String("env", "", "the environment")
	account := flags.String("account", "", "the account that gets the address")
	kind := flags.String("kind", "", "the kind of address")
	value := flags.String("address", "", "the address, exactly as its type of message gives it to core")
	if err := flags.Parse(args); err != nil {
		return err
	}
	claim := addresses.Claim{Address: addresses.Address{Kind: *kind, Value: *value}, Account: *account}
	if err := check(claim); err != nil {
		return err
	}
	cfg, err := connect(ctx, *env)
	if err != nil {
		return err
	}
	changed, err := claim.Write(ctx, dynamodb.NewFromConfig(cfg), "jmail-core-"+*env+"-main")
	if err != nil {
		return err
	}
	if changed {
		fmt.Fprintf(out, "The account %s now owns the address.\n", *account)
	} else {
		fmt.Fprintf(out, "The account %s owned the address already. Nothing changed.\n", *account)
	}
	if strings.ContainsFunc(*value, unicode.IsUpper) {
		fmt.Fprintln(out, "It has capital letters. Core compares addresses exactly, so it only works if its type gives it to core like that.")
	}
	return nil
}

var (
	accountID = regexp.MustCompile(`^[a-z0-9]+$`)
	kindName  = regexp.MustCompile(`^[a-z][a-zA-Z0-9]{0,31}$`) // as in api/openapi.yaml
)

// check finds what is wrong with a claim before AWS is asked anything.
func check(c addresses.Claim) error {
	value := c.Address.Value
	switch {
	case !accountID.MatchString(c.Account):
		return errors.New("ACCOUNT must be an account's ID, which has only small letters and digits")
	case !kindName.MatchString(c.Address.Kind):
		return errors.New("KIND must be a kind of address: a small letter, then up to 31 letters and digits")
	case value == "" || !utf8.ValidString(value) || strings.TrimSpace(value) != value:
		return errors.New("ADDRESS must be there, in UTF-8, with no spaces around it")
	case utf8.RuneCountInString(value) > 1000 || !c.Address.Fits():
		return addresses.ErrTooLong
	}
	return nil
}

const deployment = "rdk-managed/deployments/github.com/jarrod-lowe/jmail-core.json"

// place is the AWS account and the Region of an environment.
type place struct{ Account, Region string }

func deployedTo(env string) (place, error) {
	file, err := os.ReadFile(deployment)
	if err != nil {
		return place{}, err
	}
	var deployed struct{ Environments map[string]place }
	if err := json.Unmarshal(file, &deployed); err != nil {
		return place{}, err
	}
	want, ok := deployed.Environments[env]
	if !ok {
		return place{}, errors.New("ENV must be an environment that there is, such as test")
	}
	return want, nil
}

// login uses the operator's own login, and refuses one that is for another AWS account.
func login(ctx context.Context, env string) (aws.Config, error) {
	want, err := deployedTo(env)
	if err != nil {
		return aws.Config{}, err
	}
	cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(want.Region))
	if err != nil {
		return aws.Config{}, errors.New("the AWS settings can't be read: is AWS_PROFILE one that there is?")
	}
	caller, err := sts.NewFromConfig(cfg).GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return aws.Config{}, err
	}
	if aws.ToString(caller.Account) != want.Account {
		return aws.Config{}, errors.New("the login is for another AWS account than the environment's: set AWS_PROFILE")
	}
	return cfg, nil
}
