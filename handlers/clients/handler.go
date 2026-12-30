// Package clients tells a client how to connect, before anyone has logged in. Anyone can call it, so the function has
// nothing that is private, and no permission to read any.
package clients

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/clients"
)

// Handler is the code behind the clients function.
type Handler struct {
	logins map[string]api.ClientConnectionLogin // by the client's name
	live   api.ClientConnectionLive
}

// These are the names of the variables that rdk gives the function, for the clients that rdk/clients.yaml lists.
const (
	prefix   = "PEOPLE_"
	idSuffix = "_CLIENT_ID"
)

// New runs once per cold start. It refuses to start if any of a login's details is missing, or the address of the live
// updates, so a client never gets half an answer.
func New(context.Context) (*Handler, error) {
	issuer, err := variable(prefix + "ISSUER")
	if err != nil {
		return nil, err
	}
	pages, err := variable(prefix + "LOGIN_URL")
	if err != nil {
		return nil, err
	}
	h := &Handler{logins: map[string]api.ClientConnectionLogin{}}
	if h.live.Url, err = variable("LIVE_URL"); err != nil {
		return nil, err
	}
	if h.live.Host, err = variable("LIVE_HOST"); err != nil {
		return nil, err
	}
	for _, set := range os.Environ() {
		name, _, _ := strings.Cut(set, "=")
		client, isID := strings.CutSuffix(name, idSuffix)
		client, isPeople := strings.CutPrefix(client, prefix)
		if !isID || !isPeople {
			continue
		}
		id, err := variable(name)
		if err != nil {
			return nil, err
		}
		scopes, err := variable(prefix + client + "_SCOPES")
		if err != nil {
			return nil, err
		}
		// rdk writes a dash as an underscore in a variable's name, and a client's name can't have an underscore.
		h.logins[strings.ReplaceAll(strings.ToLower(client), "_", "-")] = api.ClientConnectionLogin{
			Issuer: issuer, Pages: pages, ClientId: id, Scopes: strings.Fields(scopes),
		}
	}
	if len(h.logins) == 0 {
		return nil, errors.New("there is no client")
	}
	return h, nil
}

func variable(name string) (string, error) {
	value := os.Getenv(name)
	if value == "" {
		return "", fmt.Errorf("%s is not set", name)
	}
	return value, nil
}
