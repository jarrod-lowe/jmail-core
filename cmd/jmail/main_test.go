package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestWrongInput(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		says string
	}{
		"no command":           {nil, "usage"},
		"another command":      {[]string{"other"}, "usage"},
		"an unknown option":    {[]string{"login", "-other"}, "-other"},
		"refresh for logout":   {[]string{"logout", "-refresh-addresses"}, "-refresh-addresses"},
		"another word":         {[]string{"login", "test"}, "usage"},
		"no environment":       {[]string{"login", "-env", ""}, "-env"},
		"a path":               {[]string{"login", "-env", "../test"}, "-env"},
		"not a name for paths": {[]string{"logout", "-env", "te/st"}, "-env"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.store.broken = errors.New("it asked for the password store")
			_, err := w.run(t.Context(), tc.args...)
			failsWith(t, err, tc.says)
			if strings.Contains(err.Error(), "it asked") {
				t.Error(err)
			}
		})
	}
}

func TestHelp(t *testing.T) {
	out, err := newWorld(t).run(t.Context(), "login", "-h")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, out, "usage")
}

func TestAddressesAreSaved(t *testing.T) {
	w := newWorld(t)
	for range 2 {
		if _, err := w.run(t.Context(), "login"); err != nil {
			t.Fatal(err)
		}
	}
	if w.awsCalls != 1 {
		t.Errorf("AWS was asked %d times", w.awsCalls)
	}
	contains(t, w.savedAddresses(), w.cognito.URL, madeUpClient, w.api.URL)
	if runtime.GOOS == "windows" {
		return
	}
	for path, want := range map[string]os.FileMode{w.file(): 0o600, filepath.Dir(w.file()): 0o700 | os.ModeDir} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode() != want {
			t.Errorf("the mode of %s is %v", path, info.Mode())
		}
	}
	if left, err := os.ReadDir(filepath.Dir(w.file())); err != nil || len(left) != 2 { // the other is the lock
		t.Errorf("the directory has %v, %v", left, err)
	}
}

func TestAddressesThatCannotBeRead(t *testing.T) {
	for name, content := range map[string]string{
		"empty": "", "not JSON": "{", "no client": `{"loginUrl":"https://madeup.example"}`,
		"not https": `{"loginUrl":"http://madeup.example","cliClientId":"a"}`,
		"a bad API": `{"loginUrl":"https://madeup.example","cliClientId":"a","apiUrl":"https://madeup.example/path"}`,
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.saveAddresses("", "")
			if err := os.WriteFile(w.file(), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := w.run(t.Context(), "login")
			failsWith(t, err, "-refresh-addresses")
			if w.opened != 0 || w.awsCalls != 0 {
				t.Error("it went on")
			}
			if _, err := w.run(t.Context(), "login", "-refresh-addresses"); err != nil {
				t.Fatal(err)
			}
			contains(t, w.savedAddresses(), w.cognito.URL)
		})
	}
}

// The old login belongs to the old client, so it is ended there.
func TestRefreshedAddresses(t *testing.T) {
	w := newWorld(t)
	w.saveAddresses(w.cognito.URL, "oldclient")
	w.store.saved["jmail/test"] = oldToken
	if _, err := w.run(t.Context(), "login", "-refresh-addresses"); err != nil {
		t.Fatal(err)
	}
	contains(t, w.savedAddresses(), madeUpClient)
	if !slices.Contains(w.events(), "revoke "+oldToken+" of oldclient") {
		t.Errorf("what happened is %q", w.events())
	}
}

// Until there is a new login, the old one needs the old addresses to log out.
func TestAFailedLoginKeepsTheOldAddresses(t *testing.T) {
	w := newWorld(t)
	w.saveAddresses(w.cognito.URL, "oldclient")
	w.store.saved["jmail/test"] = oldToken
	w.store.full = errMadeUp
	if _, err := w.run(t.Context(), "login", "-refresh-addresses"); err == nil {
		t.Fatal("there is no error")
	}
	contains(t, w.savedAddresses(), "oldclient")
	if !slices.Contains(w.events(), "revoke "+newToken+" of "+madeUpClient) {
		t.Errorf("what happened is %q", w.events())
	}
}

func TestLogoutFindsMissingAddresses(t *testing.T) {
	w := newWorld(t)
	w.store.saved["jmail/test"] = oldToken
	if _, err := w.run(t.Context(), "logout"); err != nil {
		t.Fatal(err)
	}
	if w.awsCalls != 1 {
		t.Errorf("AWS was asked %d times", w.awsCalls)
	}
	contains(t, w.savedAddresses(), madeUpClient)
}

func TestAWSHasNoGoodAddresses(t *testing.T) {
	for name, tc := range map[string]struct {
		published map[string]string
		says      []string
	}{
		"denied":    {nil, []string{"AWS answered AccessDeniedException", "AWS_PROFILE"}},
		"none":      {map[string]string{}, []string{"doesn't have all", "test", "AWS_PROFILE"}},
		"no API":    {map[string]string{loginURLName("test"): "https://madeup.example", clientIDName("test"): "a"}, []string{"doesn't have all"}},
		"a bad API": {map[string]string{loginURLName("test"): "https://madeup.example", clientIDName("test"): "a", apiURLName("test"): "http://madeup.example"}, []string{"API", "not a web address"}},
		"not https": {map[string]string{loginURLName("test"): "http://madeup.example", clientIDName("test"): "a", apiURLName("test"): "https://madeup.example"}, []string{"login pages", "not a web address"}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.published = tc.published
			_, err := w.run(t.Context(), "login")
			failsWith(t, err, tc.says...)
			if strings.Contains(explain(err), "someone may not") {
				t.Errorf("it shows what AWS says: %v", explain(err))
			}
			if _, err := os.Stat(w.file()); err == nil || w.opened != 0 {
				t.Error("it went on")
			}
		})
	}
}

// The first version saved no address of the API, and logging in and out doesn't need it.
func TestAddressesOfTheFirstVersion(t *testing.T) {
	w := newWorld(t)
	w.saveAddresses(w.cognito.URL, madeUpClient)
	for _, command := range []string{"login", "logout"} {
		if _, err := w.run(t.Context(), command); err != nil {
			t.Fatal(err)
		}
	}
	if w.awsCalls != 0 {
		t.Error("it asked AWS")
	}
}

// If only the API's address is new, the login from before still belongs to the login addresses. So the new one is
// saved at once, and stays if the login fails.
func TestOnlyTheAPIAddressIsNew(t *testing.T) {
	for name, before := range map[string]string{"changed": "https://old.example", "missing": ""} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			if err := writeAddresses(w.file(), addresses{LoginURL: w.cognito.URL, ClientID: madeUpClient, APIURL: before}); err != nil {
				t.Fatal(err)
			}
			w.store.saved["jmail/test"] = oldToken
			w.store.full = errMadeUp
			_, err := w.run(t.Context(), "login", "-refresh-addresses")
			failsWith(t, err, "couldn't be saved")
			contains(t, w.savedAddresses(), w.api.URL)
			w.store.only(t, oldToken)
		})
	}
}

func TestLoginURLs(t *testing.T) {
	for address, good := range map[string]bool{
		"https://madeup.example":           true,
		"https://madeup.example:8443":      true,
		"http://madeup.example":            false,
		"madeup.example":                   false,
		"https://":                         false,
		"https://:443":                     false,
		"https://someone@madeup.example":   false,
		"https://madeup.example/":          false,
		"https://madeup.example/path":      false,
		"https://madeup.example?a=b":       false,
		"https://madeup.example?":          false,
		"https://madeup.example#there":     false,
		"https://madeup.example\n.example": false,
	} {
		if err := (addresses{LoginURL: address, ClientID: "a"}).check(); (err == nil) != good {
			t.Errorf("%q gives %v", address, err)
		}
		if err := (addresses{LoginURL: "https://madeup.example", ClientID: "a", APIURL: address}).check(); (err == nil) != good {
			t.Errorf("for the API, %q gives %v", address, err)
		}
	}
}
