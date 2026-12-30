package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/internal/users"
)

// replaceLogin gives somebody who can't log in any more a new login, in place of all that they have. Cognito can't remove
// a passkey, so the old login has to go. That can't be undone, and only the old login leads from the address to the user.
// So it first says who the user is, and with their ID it can be finished from wherever it stops.
func replaceLogin(ctx context.Context, args []string, out io.Writer, o outside) error {
	flags := flag.NewFlagSet("replace-login", flag.ContinueOnError)
	env := flags.String("env", "", "the environment")
	email := flags.String("login", "", "the email address that they log in with")
	id := flags.String("user", "", "the user's ID, if the address no longer leads to them")
	dry := flags.String("dry-run", "", "1 or true to only say what it would do")
	if err := flags.Parse(args); err != nil {
		return err
	}
	dryRun, err := isDryRun(*dry)
	switch {
	case err != nil:
		return err
	case flags.NArg() > 0: // or a -dry-run after it would go unseen
		return errors.New("replace-login takes only -env, -login, -user and -dry-run")
	case !isEmail(*email):
		return errors.New("EMAIL must be the address that the person logs in with, and nothing else")
	case *id != "" && !accountID.MatchString(*id):
		return errors.New("USER must be a user's ID, which has only small letters and digits")
	}
	cfg, err := o.connect(ctx, *env)
	if err != nil {
		return err
	}
	pool, err := poolOf(ctx, cfg, *env)
	if err != nil {
		return err
	}
	r := replacement{pool: pool, client: dynamodb.NewFromConfig(cfg), table: "jmail-core-" + *env + "-main", email: *email}
	if err := r.look(ctx, *id); err != nil {
		return err
	}
	finish := fmt.Sprintf("make replace-login ENV=%s USER=%s EMAIL=<the same address>", *env, r.person.ID)
	fmt.Fprintf(out, "User: %s, with the ID %s\nAccounts: %d\nLogins that go: %d linked to them, and %d in the user pool\n",
		r.person.Name, r.person.ID, len(r.person.Accounts), len(r.person.Logins), len(r.remove))
	if !r.exists {
		fmt.Fprintln(out, "Nobody logs in with that address now, so check that it is the right one.")
	}
	if dryRun {
		_, err := fmt.Fprintln(out, "This was a dry run, so nothing changed.")
		return err
	}
	fmt.Fprintf(out, "If this stops before it says that it is done, finish it with:\n  %s\n", finish)
	fmt.Fprintf(out, "The logins can't be brought back. Type %s to replace them with a new one: ", *env)
	if !typed(ctx, o.in, *env) {
		fmt.Fprintln(out)
		return fmt.Errorf("nothing changed, as nobody typed %s", *env)
	}
	password, err := r.do(ctx)
	if err != nil {
		fmt.Fprintf(out, "It isn't finished. To finish it:\n  %s\n", finish)
		if ctx.Err() != nil {
			return errors.New("some of it may be done")
		}
		return err
	}
	_, err = fmt.Fprintf(out, `Done. %s has a new login with that address, and the old ones are gone.
Password for the first login: %s
It isn't shown again, and works for 7 days. Cognito then asks for a new one.
`, r.person.Name, password)
	return err
}

// replacement is one user's change of login.
type replacement struct {
	pool         pool
	client       *dynamodb.Client
	table, email string

	person users.Person
	remove []string // the user pool's names of the logins that go
	exists bool     // whether somebody has the address now
}

// look finds out who it is about, by their ID if there is one, and which logins go. It changes nothing.
func (r *replacement) look(ctx context.Context, id string) error {
	found, err := r.pool.find(ctx, byEmail, r.email)
	if err != nil {
		return err
	}
	if len(found) > 1 {
		return errSeveral
	}
	if len(found) == 1 {
		r.exists = true
		r.remove = []string{found[0].name}
		owner, err := users.Of(ctx, r.client, r.table, found[0].login)
		switch {
		case errors.Is(err, users.ErrNobody) && id == "":
			return errors.New("the login with that address belongs to no user of jmail: say whose it should be, with USER")
		case errors.Is(err, users.ErrNobody): // left from a run that stopped, or made by hand
		case err != nil:
			return err
		case id != "" && owner.ID != id:
			return errors.New("the login with that address belongs to another user than USER")
		default:
			id = owner.ID
		}
	}
	if id == "" {
		return errors.New("nobody logs in with exactly that address: if their login is gone already, say who they are, with USER")
	}
	if r.person, err = users.Find(ctx, r.client, r.table, id); err != nil {
		return err
	}
	for _, login := range r.person.Logins {
		if login.Issuer != r.pool.issuer || len(found) == 1 && login == found[0].login {
			continue // jmail can only unlink a login that another provider has
		}
		others, err := r.pool.find(ctx, bySub, login.Subject)
		if err != nil {
			return err
		}
		for _, other := range others {
			r.remove = append(r.remove, other.name)
		}
	}
	return nil
}

// do makes the change, and gives the password for the first use of the new login.
func (r *replacement) do(ctx context.Context) (string, error) {
	for _, name := range r.remove {
		if err := r.pool.remove(ctx, name); err != nil {
			return "", err
		}
	}
	login, password, err := r.pool.add(ctx, r.email)
	if err != nil {
		return "", err
	}
	return password, users.Replace(ctx, r.client, r.table, r.person, login)
}
