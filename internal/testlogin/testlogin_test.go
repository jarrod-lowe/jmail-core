package testlogin_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/internal/testlogin/fakelogin"
)

func TestToken(t *testing.T) {
	for name, set := range map[string]func(*fakelogin.AWS){
		"at once":                     func(*fakelogin.AWS) {},
		"after a while":               func(a *fakelogin.AWS) { a.Unknown = 20 },
		"after a run that was killed": func(a *fakelogin.AWS) { a.OtherRun = 11 * time.Minute },
	} {
		t.Run(name, func(t *testing.T) {
			world := fakelogin.New(t)
			set(world)
			token, err := world.Login(world.Config()).Token(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if token != fakelogin.Token {
				t.Error("it isn't the token")
			}
			if world.Made() != 1 || world.Left() != 0 {
				t.Errorf("it made %d secrets, and left %d", world.Made(), world.Left())
			}
		})
	}
}

func TestNoToken(t *testing.T) {
	for name, tc := range map[string]struct {
		set  func(*fakelogin.AWS)
		says string
		left int
	}{
		"Cognito never knows the secret":  {func(a *fakelogin.AWS) { a.Unknown = 1000 }, "400 invalid_client", 0},
		"another run is logging in":       {func(a *fakelogin.AWS) { a.OtherRun = time.Minute }, "another run", 1},
		"the secret can't be deleted":     {func(a *fakelogin.AWS) { a.KeepSecret = true }, "couldn't be deleted (InternalErrorException)", 1},
		"there is no test login":          {func(a *fakelogin.AWS) { a.NoLogin = true }, "no test login", 0},
		"the role may not add a secret":   {func(a *fakelogin.AWS) { a.Refused = "AddUserPoolClientSecret" }, "NotAuthorizedException", 0},
		"the login pages have no address": {func(a *fakelogin.AWS) { a.LoginURL = " " }, "login-url", 0},
		"their address isn't safe":        {func(a *fakelogin.AWS) { a.LoginURL = "http://login.example" }, "login-url", 0},
	} {
		t.Run(name, func(t *testing.T) {
			world := fakelogin.New(t)
			tc.set(world)
			token, err := world.Login(world.Config()).Token(t.Context())
			if err == nil || !strings.Contains(err.Error(), tc.says) {
				t.Fatalf("the error is %v", err)
			}
			if token != "" {
				t.Error("there is a token as well as an error")
			}
			for _, private := range []string{fakelogin.Secret, fakelogin.Token} {
				if strings.Contains(err.Error(), private) {
					t.Error("the error has the secret or the token in it")
				}
			}
			if world.Left() != tc.left {
				t.Errorf("%d secrets are left, not %d", world.Left(), tc.left)
			}
		})
	}
}

// As with Ctrl-C.
func TestTheSecretIsDeletedIfItIsStopped(t *testing.T) {
	world := fakelogin.New(t)
	ctx, stop := context.WithCancel(t.Context())
	world.OnToken, world.Unknown = stop, 1000
	if _, err := world.Login(world.Config()).Token(ctx); err == nil || err.Error() != "the login was stopped" {
		t.Errorf("the error is %v", err)
	}
	if world.Made() != 1 || world.Left() != 0 {
		t.Errorf("it made %d secrets, and left %d", world.Made(), world.Left())
	}
}
