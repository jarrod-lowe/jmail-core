package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"

	"golang.org/x/oauth2"
)

// login has the person log in with the browser, and saves the refresh token.
func (o outside) login(ctx context.Context, env string, refresh bool, out io.Writer) error {
	if err := checkPasswords(o.passwords, env); err != nil {
		return err
	}
	now, old, err := o.findAddresses(ctx, env, refresh)
	if err != nil {
		return err
	}
	listeners, err := o.listen()
	if err != nil {
		return err
	}
	c := o.cognito(now)
	state, verifier := rand.Text(), oauth2.GenerateVerifier()
	limited, cancel := context.WithTimeout(ctx, o.loginLimit)
	defer cancel()

	var issued, previous string // refresh tokens
	b := newBrowserReturn(state, c.logoutLink(), func(code string) error {
		var err error
		if issued, err = c.exchange(limited, code, verifier); err != nil {
			return err
		}
		previous, err = o.keep(env, issued, now, old)
		return err
	})
	defer b.serve(listeners)()

	o.show(c.loginLink(state, verifier), out)
	ended := b.wait(limited)
	if !ended.leaving {
		return ended.err
	}
	wait, cancelWait := context.WithTimeout(ctx, o.doneWait)
	defer cancelWait()

	// From here on Ctrl-C only ends the waiting, so that no login is left that nobody knows of.
	finish := context.WithoutCancel(ctx)
	switch {
	case ended.err != nil && issued != "":
		err = fmt.Errorf("the login couldn't be saved, so it is ended again: %w", ended.err)
		if failed := c.revoke(finish, issued); failed != nil {
			err = fmt.Errorf("the login couldn't be saved: %w. It couldn't be ended either (%w), so Cognito keeps it for 30 days", ended.err, failed)
		}
	case ended.err != nil:
		err = fmt.Errorf("the login didn't work: %w", ended.err)
	default:
		fmt.Fprintf(out, "You're logged in to %s, for 30 days.\n", env) // the default of rdk, which rdk/people.yaml keeps
		if previous != "" {
			if failed := o.cognito(old).revoke(finish, previous); failed != nil {
				fmt.Fprintf(out, "Warning: your login from before couldn't be ended (%v). It ends by itself within 30 days.\n", failed)
			}
		}
	}

	select {
	case <-b.done:
	case <-wait.Done():
		fmt.Fprintf(out, "The browser may still be logged in to Cognito. To log it out, open this link. The page after it won't load:\n%s\n", c.logoutLink())
	}
	return err
}

// show opens the login page, and always prints its link too.
func (o outside) show(link string, out io.Writer) {
	fmt.Fprintf(out, "Log in with your browser. Use this link if the browser doesn't open:\n%s\n", link)
	if o.open(link) != nil {
		fmt.Fprintln(out, "The browser didn't open.")
	}
}

// keep saves a new login, and the addresses that it belongs to if they changed. It gives the token of the login that
// was there before, if any.
func (o outside) keep(env, token string, now, old addresses) (previous string, err error) {
	if previous, err = savedToken(o.passwords, env); err != nil {
		return "", err
	}
	if now == old {
		return previous, replaceToken(o.passwords, env, token, previous)
	}
	file, err := o.addressFile(env)
	if err != nil {
		return "", err
	}
	if err := writeAddresses(file, now); err != nil {
		return "", err
	}
	if err := replaceToken(o.passwords, env, token, previous); err != nil {
		return "", errors.Join(err, writeAddresses(file, old)) // the login from before is still there
	}
	return previous, nil
}

// logout ends the login at Cognito, and then forgets it.
func (o outside) logout(ctx context.Context, env string, out io.Writer) error {
	token, err := savedToken(o.passwords, env)
	if err != nil {
		return err
	}
	if token == "" {
		fmt.Fprintf(out, "You aren't logged in to %s.\n", env)
		return nil
	}
	now, _, err := o.findAddresses(ctx, env, false)
	if err != nil {
		return err
	}
	if err := o.cognito(now).revoke(ctx, token); err != nil {
		return fmt.Errorf("you are still logged in to %s, as the login couldn't be ended: %w", env, err)
	}
	// Another window may have logged in while Cognito was asked. That login has to stay, or nobody could end it.
	if still, err := savedToken(o.passwords, env); err == nil && still != token && still != "" {
		return fmt.Errorf("the login to %s is ended, but you logged in again meanwhile: run `jmail logout` again to end that one too", env)
	}
	if err := o.passwords.Delete(service, env); err != nil {
		return fmt.Errorf("the login to %s is ended, but the computer's password store still has it: %s", env, printable(err.Error()))
	}
	fmt.Fprintf(out, "You're logged out of %s.\n", env)
	return nil
}
