package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
	"github.com/jarrod-lowe/jmail-core/internal/users"
)

var language = regexp.MustCompile(`^[A-Za-z]{2,8}(-[A-Za-z0-9]{1,8})*$`) // as in api/openapi.yaml

// createUser makes a user of jmail, with an account, for somebody who can log in already. It finds their login by their
// email address, which it neither stores nor shows.
func createUser(ctx context.Context, args []string, out io.Writer, connect connector) error {
	flags := flag.NewFlagSet("create-user", flag.ContinueOnError)
	env := flags.String("env", "", "the environment")
	name := flags.String("name", "", "what the user is called")
	email := flags.String("login", "", "the email address that they log in with")
	accountName := flags.String("account-name", "", "what their account is called, if not the same")
	lang := flags.String("language", "", "the account's language, as a tag of BCP 47, if not en")
	if err := flags.Parse(args); err != nil {
		return err
	}
	settings := rows.Settings{Name: cmp.Or(*accountName, *name), Language: cmp.Or(*lang, "en")}
	switch {
	case !users.GoodName(*name) || !users.GoodName(settings.Name):
		return fmt.Errorf("NAME, and ACCOUNT_NAME if there is one, must have 1 to %d characters, with no spaces around them", users.MaxName)
	case !language.MatchString(settings.Language):
		return errors.New("LANGUAGE must be a language tag, such as en or en-NZ")
	case !isEmail(*email):
		return errors.New("EMAIL must be the address that the person logs in with, and nothing else")
	}
	cfg, err := connect(ctx, *env)
	if err != nil {
		return err
	}
	login, err := loginOf(ctx, cfg, *env, *email)
	if err != nil {
		return err
	}
	made, err := users.Create(ctx, dynamodb.NewFromConfig(cfg), "jmail-core-"+*env+"-main", login, *name, settings)
	if err != nil {
		return err
	}
	accounts := strings.Join(made.Accounts, ", ")
	switch {
	case made.New:
		fmt.Fprintf(out, "The user is made, with the account %s.\n", accounts)
	case accounts == "":
		fmt.Fprintln(out, "The login belongs to a user already, who has no account. Nothing changed.")
	default:
		fmt.Fprintf(out, "The login belongs to a user already, with the account %s. Nothing changed.\n", accounts)
	}
	return nil
}

// isEmail says whether this can go in a filter of Cognito's as it is. A quote or a backslash could change what the
// filter means, so an address with one is refused.
func isEmail(s string) bool {
	before, after, _ := strings.Cut(s, "@")
	return before != "" && after != "" && utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool {
		return r == '"' || r == '\\' || unicode.IsSpace(r) || unicode.IsControl(r)
	})
}

// loginOf finds who logs in to the environment with this address.
func loginOf(ctx context.Context, cfg aws.Config, env, email string) (users.Login, error) {
	pool, err := poolOf(ctx, cfg, env)
	if err != nil {
		return users.Login{}, err
	}
	found, err := pool.find(ctx, byEmail, email)
	switch {
	case err != nil:
		return users.Login{}, err
	case len(found) == 0:
		return users.Login{}, errors.New("nobody logs in with exactly that address: add them to the user pool first")
	case len(found) > 1:
		return users.Login{}, errSeveral
	case !found[0].enabled:
		return users.Login{}, errors.New("that login is disabled")
	}
	return found[0].login, nil
}
