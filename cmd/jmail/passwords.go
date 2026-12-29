package main

import (
	"errors"
	"fmt"

	"github.com/zalando/go-keyring"
)

// passwords is the computer's password store: Keychain on macOS, and the Secret Service on Linux.
type passwords interface {
	Get(service, user string) (string, error) // keyring.ErrNotFound if there is none
	Set(service, user, password string) error
	Delete(service, user string) error
}

type systemPasswords struct{}

func (systemPasswords) Get(service, user string) (string, error) { return keyring.Get(service, user) }
func (systemPasswords) Set(service, user, password string) error {
	return keyring.Set(service, user, password)
}
func (systemPasswords) Delete(service, user string) error { return keyring.Delete(service, user) }

const (
	service      = "jmail"       // holds one refresh token for each environment, and nothing else
	checkService = "jmail-check" // holds a word for a moment, to see that the store works
)

// checkPasswords finds out whether a login can be saved, before anyone goes through one. There is no other place
// to save it: a file could be read by others.
func checkPasswords(p passwords, env string) error {
	err := put(p, checkService, env, "works")
	if err == nil {
		err = p.Delete(checkService, env)
	}
	if err != nil {
		return fmt.Errorf("the computer's password store doesn't work, and a login can't be saved anywhere else: %s", printable(err.Error()))
	}
	return nil
}

// savedToken gives the refresh token of an environment, or "" if there is none.
func savedToken(p passwords, env string) (string, error) {
	token, err := p.Get(service, env)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("the computer's password store can't be read: %s", printable(err.Error()))
	}
	return token, nil
}

// saveToken never says what the store said, as it was given the token.
func saveToken(p passwords, env, token string) error {
	err := put(p, service, env, token)
	if errors.Is(err, keyring.ErrSetDataTooBig) {
		return errors.New("it is too big for the computer's password store")
	}
	if err != nil {
		return errors.New("the computer's password store didn't take it")
	}
	return nil
}

// replaceToken saves a token in the place of the previous one, or of none. If that fails, it puts the previous one
// back, as the store may have taken the new one and only failed to give it back.
func replaceToken(p passwords, env, token, previous string) error {
	err := saveToken(p, env, token)
	if err == nil {
		return nil
	}
	if still, failed := savedToken(p, env); failed == nil && still == previous {
		return err
	}
	if previous == "" {
		if failed := p.Delete(service, env); failed != nil && !errors.Is(failed, keyring.ErrNotFound) {
			return fmt.Errorf("%w, and may still have it: run `jmail logout`", err)
		}
		return err
	}
	if put(p, service, env, previous) != nil {
		return fmt.Errorf("%w, and may have lost the login from before, which ends by itself within 30 days", err)
	}
	return err
}

// put saves a value and reads it back, so that a store that fails without a word is noticed.
func put(p passwords, service, user, value string) error {
	if err := p.Set(service, user, value); err != nil {
		return err
	}
	got, err := p.Get(service, user)
	if err != nil {
		return err
	}
	if got != value {
		return errors.New("it gave back something else than it was given")
	}
	return nil
}
