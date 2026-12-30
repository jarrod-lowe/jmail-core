package smoke_test

import (
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

// tokenLasts is how long rdk makes a token of a test login good for.
const tokenLasts = 15 * time.Minute

// wrongWithToken says what is wrong with a token of a test login, without any of the token. It doesn't check the
// signature.
func wrongWithToken(token, pool, client string) []string {
	var claims struct {
		Issuer  string `json:"iss"`
		Client  string `json:"client_id"`
		Use     string `json:"token_use"`
		Scope   string `json:"scope"`
		Issued  int64  `json:"iat"`
		Expires int64  `json:"exp"`
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return []string{"the token cannot be read"}
	}
	body, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || json.Unmarshal(body, &claims) != nil {
		return []string{"the token cannot be read"}
	}
	var wrong []string
	if !strings.HasPrefix(claims.Issuer, "https://") || !strings.HasSuffix(claims.Issuer, "/"+pool) {
		wrong = append(wrong, "the token is not from our pool")
	}
	if claims.Client != client {
		wrong = append(wrong, "the token is not the test login's")
	}
	if claims.Use != "access" {
		wrong = append(wrong, "it is not an access token")
	}
	if claims.Scope != "jmail-core/api" {
		wrong = append(wrong, "its scope is not jmail-core/api alone")
	}
	if lasts := time.Duration(claims.Expires-claims.Issued) * time.Second; lasts != tokenLasts {
		wrong = append(wrong, "it lasts "+lasts.String()+", not "+tokenLasts.String())
	}
	return wrong
}

// wrongWithToken's own tests need nothing that is deployed, so they run with the unit tests.
func TestWrongWithToken(t *testing.T) {
	const pool, client = "ap-southeast-2_Example", "exampleclient"
	good := func() map[string]any {
		return map[string]any{
			"iss": "https://issuer-cognito-idp.ap-southeast-2.amazonaws.com/" + pool, "client_id": client,
			"token_use": "access", "scope": "jmail-core/api", "iat": 1000, "exp": 1900,
		}
	}
	for name, test := range map[string]struct {
		change map[string]any
		want   []string
	}{
		"good":            {nil, nil},
		"another pool":    {map[string]any{"iss": "https://issuer-cognito-idp.ap-southeast-2.amazonaws.com/x" + pool}, []string{"the token is not from our pool"}},
		"another app":     {map[string]any{"client_id": "other"}, []string{"the token is not the test login's"}},
		"an ID token":     {map[string]any{"token_use": "id"}, []string{"it is not an access token"}},
		"no scope":        {map[string]any{"scope": ""}, []string{"its scope is not jmail-core/api alone"}},
		"one scope more":  {map[string]any{"scope": "jmail-core/api jmail-core/other"}, []string{"its scope is not jmail-core/api alone"}},
		"lasts too long":  {map[string]any{"exp": 4600}, []string{"it lasts 1h0m0s, not 15m0s"}},
		"everything else": {map[string]any{"iss": 1}, []string{"the token cannot be read"}},
	} {
		t.Run(name, func(t *testing.T) {
			claims := good()
			for k, v := range test.change {
				claims[k] = v
			}
			body, err := json.Marshal(claims)
			if err != nil {
				t.Fatal(err)
			}
			token := "e30." + base64.RawURLEncoding.EncodeToString(body) + ".signature"
			if got := wrongWithToken(token, pool, client); !slices.Equal(got, test.want) {
				t.Errorf("got %q, want %q", got, test.want)
			}
		})
	}
	for _, token := range []string{"", "one", "a.!.c", "a.b.c.d"} {
		if got := wrongWithToken(token, pool, client); len(got) != 1 {
			t.Errorf("a token of the wrong form gives %q", got)
		}
	}
}
