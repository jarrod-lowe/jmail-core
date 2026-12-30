package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
)

// addresses say where to log in, and as which client, and where the API is. They are no secret.
type addresses struct {
	LoginURL string `json:"loginUrl"`
	ClientID string `json:"cliClientId"`
	APIURL   string `json:"apiUrl,omitempty"` // empty in a file that the first version of this command saved
}

// sameLogin says whether a login at one of these is also one at the other. The address of the API has no part in that.
func (a addresses) sameLogin(b addresses) bool {
	return a.LoginURL == b.LoginURL && a.ClientID == b.ClientID
}

// check refuses anything but https and a host, as the login is sent there.
func (a addresses) check() error {
	if !onlyHost(a.LoginURL) {
		return errors.New("the address of the login pages is not a web address with https and only a host")
	}
	if a.APIURL != "" && !onlyHost(a.APIURL) {
		return errors.New("the address of the API is not a web address with https and only a host")
	}
	if a.ClientID == "" {
		return errors.New("there is no client ID")
	}
	return nil
}

func onlyHost(address string) bool {
	u, err := url.Parse(address)
	return err == nil && u.Hostname() != "" && address == "https://"+u.Host
}

// These are the names that rdk/addresses.yaml leads to.
func loginURLName(env string) string { return "/published/" + env + "/jmail-core/login/login-url" }
func clientIDName(env string) string { return "/published/" + env + "/jmail-core/login/cli-client-id" }
func apiURLName(env string) string   { return "/published/" + env + "/jmail-core/api/url" }

func (o outside) addressFile(env string) (string, error) {
	dir, err := o.configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "jmail", env+".json"), nil
}

// findAddresses gives the addresses to use now, and those that a saved login belongs to, as far as is known. It asks
// AWS only when there are none saved, or if refresh is true.
//
// If a login at one is no login at the other, the new ones aren't saved yet: until there is a new login, logging out
// needs the old ones.
func (o outside) findAddresses(ctx context.Context, env string, refresh bool) (now, old addresses, err error) {
	file, err := o.addressFile(env)
	if err != nil {
		return now, old, err
	}
	old, err = readAddresses(file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) && !refresh {
		return now, old, fmt.Errorf("%s can't be used: `jmail login -env %s -refresh-addresses` replaces it", file, env)
	}
	if err == nil && !refresh {
		return old, old, nil
	}
	known := err == nil
	if now, err = o.askAddresses(ctx, env); err != nil {
		return now, old, err
	}
	if known && !now.sameLogin(old) {
		return now, old, nil
	}
	return now, now, writeAddresses(file, now)
}

// findAPI gives the addresses with the API's among them. If only that one isn't saved, it asks AWS for it.
func (o outside) findAPI(ctx context.Context, env string) (addresses, error) {
	saved, _, err := o.findAddresses(ctx, env, false)
	if err != nil || saved.APIURL != "" {
		return saved, err
	}
	now, err := o.askAddresses(ctx, env)
	if err != nil {
		return addresses{}, err
	}
	if !now.sameLogin(saved) { // the saved login belongs to the old ones, so they have to stay until there is a new one
		return addresses{}, fmt.Errorf("the login addresses of %s have changed: run `jmail login -env %s -refresh-addresses`", env, env)
	}
	file, err := o.addressFile(env)
	if err != nil {
		return addresses{}, err
	}
	return now, writeAddresses(file, now)
}

// askAddresses reads the addresses that core publishes.
func (o outside) askAddresses(ctx context.Context, env string) (addresses, error) {
	cfg, err := o.aws(ctx)
	if err != nil {
		return addresses{}, err
	}
	answer, err := ssm.NewFromConfig(cfg).GetParameters(ctx, &ssm.GetParametersInput{
		Names: []string{loginURLName(env), clientIDName(env), apiURLName(env)},
	})
	if ctx.Err() != nil {
		return addresses{}, errStopped
	}
	if err != nil {
		return addresses{}, err
	}
	if len(answer.Parameters) != 3 {
		return addresses{}, fmt.Errorf("AWS doesn't have all the addresses of the environment %s: is AWS_PROFILE for jmail's account?", env)
	}
	var found addresses
	for _, p := range answer.Parameters {
		switch aws.ToString(p.Name) {
		case loginURLName(env):
			found.LoginURL = aws.ToString(p.Value)
		case clientIDName(env):
			found.ClientID = aws.ToString(p.Value)
		case apiURLName(env):
			found.APIURL = aws.ToString(p.Value)
		}
	}
	return found, found.check()
}

func readAddresses(file string) (addresses, error) {
	content, err := os.ReadFile(file)
	if err != nil {
		return addresses{}, err
	}
	var a addresses
	if err := json.Unmarshal(content, &a); err != nil {
		return addresses{}, err
	}
	if err := a.check(); err != nil {
		return addresses{}, err
	}
	return a, nil
}

// writeAddresses replaces the file in one step, so that it is never half written.
func writeAddresses(file string, a addresses) error {
	content, err := json.Marshal(a)
	if err != nil {
		return err
	}
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	draft, err := os.CreateTemp(dir, "*.tmp") // only its owner can read it
	if err != nil {
		return err
	}
	_, err = draft.Write(append(content, '\n'))
	if err = errors.Join(err, draft.Close()); err == nil {
		err = os.Rename(draft.Name(), file)
	}
	if err != nil {
		_ = os.Remove(draft.Name())
	}
	return err
}
