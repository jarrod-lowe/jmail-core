package clients

import (
	"strings"
	"testing"
)

func TestNewNeedsItsVariables(t *testing.T) {
	for name, tc := range map[string]struct {
		unset []string
		want  string
	}{
		"no issuer":                 {[]string{"PEOPLE_ISSUER"}, "PEOPLE_ISSUER"},
		"no address to listen at":   {[]string{"LIVE_URL"}, "LIVE_URL"},
		"no host to listen at":      {[]string{"LIVE_HOST"}, "LIVE_HOST"},
		"no login pages":            {[]string{"PEOPLE_LOGIN_URL"}, "PEOPLE_LOGIN_URL"},
		"a client with no scopes":   {[]string{"PEOPLE_WEB_SCOPES"}, "PEOPLE_WEB_SCOPES"},
		"a client with an empty ID": {[]string{"PEOPLE_WEB_CLIENT_ID"}, "PEOPLE_WEB_CLIENT_ID"},
	} {
		t.Run(name, func(t *testing.T) {
			configured(t)
			for _, variable := range tc.unset {
				t.Setenv(variable, "")
			}
			if _, err := New(t.Context()); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the error is %v, and doesn't name %s", err, tc.want)
			}
		})
	}
}

func TestNewNeedsAClient(t *testing.T) {
	t.Setenv("PEOPLE_ISSUER", "https://issuer.madeup.example/pool")
	t.Setenv("PEOPLE_LOGIN_URL", "https://login.madeup.example")
	t.Setenv("LIVE_URL", "wss://live.madeup.example/event/realtime")
	t.Setenv("LIVE_HOST", "events.madeup.example")
	if _, err := New(t.Context()); err == nil || !strings.Contains(err.Error(), "client") {
		t.Error("it starts with no client")
	}
}
