package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
)

func claim(account, kind, address string) []string {
	return []string{"claim-address", "-env", "test", "-account", account, "-kind", kind, "-address", address}
}

func TestClaimAddress(t *testing.T) {
	for name, tc := range map[string]struct {
		address, owner string
		says           []string
		wrong          string
	}{
		"nobody's":              {address: "a@madeup.example", says: []string{"madeup1 now owns"}},
		"with capitals":         {address: "A@madeup.example", says: []string{"now owns", "capital letters"}},
		"the account's already": {address: "a@madeup.example", owner: "madeup1", says: []string{"owned the address already"}},
		"another account's":     {address: "a@madeup.example", owner: "madeup2", wrong: "another account owns the address"},
	} {
		t.Run(name, func(t *testing.T) {
			server := dynamotest.New(t, func(r dynamotest.Request) (int, string) {
				if tc.owner != "" {
					return http.StatusOK, `{"Item":{"account":{"S":"` + tc.owner + `"}}}`
				}
				return http.StatusOK, `{}`
			})
			var out strings.Builder
			err := run(t.Context(), claim("madeup1", "madeup", tc.address), &out,
				outside{connect: func(context.Context, string) (aws.Config, error) { return server.Config(), nil }})
			if tc.wrong == "" && err != nil || tc.wrong != "" && (err == nil || explain(err) != tc.wrong) {
				t.Errorf("the error is %v", err)
			}
			for _, says := range tc.says {
				if !strings.Contains(out.String(), says) {
					t.Errorf("it doesn't say %q: %s", says, out.String())
				}
			}
			if strings.Contains(out.String(), tc.address) {
				t.Error("it shows the address")
			}
			if table := server.Requests()[0].Body["TableName"]; table != "jmail-core-test-main" {
				t.Errorf("the table is %v", table)
			}
		})
	}
}

// noLogin fails the test if anything asks for an AWS login.
func noLogin(t *testing.T) outside {
	return outside{connect: func(context.Context, string) (aws.Config, error) {
		t.Error("it asked for a login")
		return aws.Config{}, errors.New("no login")
	}}
}

func TestWrongInputIsRefusedBeforeAWSIsAsked(t *testing.T) {
	for name, args := range map[string][]string{
		"no command":           nil,
		"another command":      {"release-address"},
		"no account":           claim("", "madeup", "a"),
		"not an account":       claim("Made Up", "madeup", "a"),
		"not a kind":           claim("madeup1", "Made#up", "a"),
		"no address":           claim("madeup1", "madeup", ""),
		"spaces around it":     claim("madeup1", "madeup", "a "),
		"too long":             claim("madeup1", "madeup", strings.Repeat("a", 1001)),
		"too long, as bytes":   claim("madeup1", "madeup", strings.Repeat("é", 600)),
		"an unknown parameter": append(claim("madeup1", "madeup", "a"), "-other"),
	} {
		t.Run(name, func(t *testing.T) {
			err := run(t.Context(), args, &strings.Builder{}, noLogin(t))
			if err == nil {
				t.Error("there is no error")
			}
		})
	}
}

func TestAWSErrorsAreOnlyNamed(t *testing.T) {
	server := dynamotest.New(t, func(dynamotest.Request) (int, string) { return dynamotest.Denied() })
	err := run(t.Context(), claim("madeup1", "madeup", "a"), &strings.Builder{},
		outside{connect: func(context.Context, string) (aws.Config, error) { return server.Config(), nil }})
	if err == nil || explain(err) != "AWS answered AccessDeniedException" {
		t.Errorf("the error is %v", err)
	}
}
