package live

import (
	"bytes"
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Request is a request to listen, as AWS AppSync hands it to the function. It keeps only what
// the check needs, and never the token itself, which is in the event too. Only this package can
// read it, and to print one shows nothing.
type Request struct {
	unusable  string // why it cannot be used, or ""
	claims    map[string]string
	namespace string
	segments  []string
	operation string
}

// UnmarshalJSON never fails: the Lambda library would log such an error, or give it to whoever
// asks. A request that it cannot read is one that is refused.
func (r *Request) UnmarshalJSON(b []byte) error {
	*r = Request{unusable: "the event is not a request to listen as rdk knows it"}
	var event struct {
		Identity struct {
			Claims map[string]json.RawMessage `json:"claims"`
		} `json:"identity"`
		Info struct {
			Channel struct {
				Path     string   `json:"path"`
				Segments []string `json:"segments"`
			} `json:"channel"`
			Namespace struct {
				Name string `json:"name"`
			} `json:"channelNamespace"`
			Operation string `json:"operation"`
		} `json:"info"`
	}
	if json.Unmarshal(b, &event) != nil {
		return nil
	}
	path, segments := event.Info.Channel.Path, event.Info.Channel.Segments
	switch {
	case len(segments) == 0:
		return nil
	case strings.Contains(path, "*") || slices.ContainsFunc(segments, func(s string) bool { return strings.Contains(s, "*") }):
		r.unusable = "it is for several channels at once"
		return nil
	case !slices.Equal(strings.Split(strings.Trim(path, "/ "), "/"), segments):
		r.unusable = "the channel is written in two ways"
		return nil
	}
	*r = Request{claims: map[string]string{}, namespace: event.Info.Namespace.Name, segments: segments, operation: event.Info.Operation}
	for name, raw := range event.Identity.Claims {
		if text, ok := textOf(raw); ok {
			r.claims[name] = text
		}
	}
	return nil
}

// textOf is a claim that is a text or a number, as a text. No other is used.
func textOf(raw json.RawMessage) (string, bool) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if d.Decode(&v) != nil {
		return "", false
	}
	switch v := v.(type) {
	case string:
		return v, true
	case json.Number:
		return v.String(), true
	}
	return "", false
}

// String shows nothing of the request, in every form of print.
func (Request) String() string { return "a request to listen" }

// GoString is String for %#v.
func (r Request) GoString() string { return r.String() }

// MarshalJSON is String for JSON, which is what the log writes.
func (r Request) MarshalJSON() ([]byte, error) { return json.Marshal(r.String()) }

// TokenClaim is a claim of the login token, whose signature, pool and expiry AWS has checked. It is
// for the function's limits. It is "" for a token that is not there, or that is not an access token.
func (r Request) TokenClaim(name string) string {
	if r.unusable != "" || r.claims["token_use"] != "access" {
		return ""
	}
	return r.claims[name]
}

// usable is what a channel's value may be: AWS's own rule for one part of a channel.
var usable = regexp.MustCompile(`^[A-Za-z0-9-]{1,50}$`)

func allUsable(values []string) bool {
	return !slices.ContainsFunc(values, func(v string) bool { return !usable.MatchString(v) })
}

// timeOf reads the seconds since 1970, or returns the zero time.
func timeOf(claim string) time.Time {
	const year9999 = 253402300799
	seconds, err := strconv.ParseFloat(claim, 64)
	if err != nil || math.IsNaN(seconds) || seconds < 1 || seconds > year9999 {
		return time.Time{}
	}
	return time.Unix(int64(seconds), 0).UTC()
}
