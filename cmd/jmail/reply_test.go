package main

import (
	"net/http"
	"strings"
	"testing"
)

func TestReplies(t *testing.T) {
	for name, tc := range map[string]struct {
		body     string
		terminal string
	}{
		"keeps the order and the numbers": {`{"b":1.0,"a":[1e3,{}],"<":"\u0041"}`, "{\n  \"b\": 1.0,\n  \"a\": [\n    1e3,\n    {}\n  ],\n  \"<\": \"\\u0041\"\n}\n"},
		"other languages":                 {`"Kia ora, ā 日本 🙂"`, `"Kia ora, ā 日本 🙂"` + "\n"},
		"space around it":                 {" 1 \r\n\n", "1\n"},
		"C0, DEL and C1":                  {"[\"\x7f\u0085\u009b2J\"]", "[\n  \"\\u007f\\u0085\\u009b2J\"\n]\n"},
		"text that turns round or hides":  {"\"\u202e\u2066\u200b\u200d\ufeff\u00ad\u2028\"", `"\u202e\u2066\u200b\u200d\ufeff\u00ad\u2028"` + "\n"},
		"hidden above U+FFFF":             {"\"\U000e0041\"", `"\udb40\udc41"` + "\n"},
		"broken text":                     {"\"\x9b2J\"", `"\ufffd2J"` + "\n"},
		"nothing":                         {"", ""},
		"not JSON":                        {"<b>\x1b[2J\n\u202eno", "The reply isn't JSON. It starts with: <b>[2Jno\n"},
	} {
		t.Run(name, func(t *testing.T) {
			for _, screen := range []bool{false, true} {
				w := newCallWorld(t)
				w.screen = screen
				w.answers(http.StatusOK, tc.body)
				out, err := w.run(t.Context(), "call", "GET", "/v1/x")
				if err != nil {
					t.Fatal(err)
				}
				want := tc.body
				if screen {
					want = tc.terminal
				}
				if out != want {
					t.Errorf("with a terminal %v, it prints %q, not %q", screen, out, want)
				}
			}
		})
	}
}

func TestALongReplyThatIsNotJSON(t *testing.T) {
	w := newCallWorld(t)
	w.screen = true
	w.answers(http.StatusBadGateway, strings.Repeat("long", 1000))
	out, err := w.run(t.Context(), "call", "GET", "/v1/x")
	failsWith(t, err, "502")
	if len(out) > 300 {
		t.Errorf("it prints %d bytes", len(out))
	}
}

func TestNoContent(t *testing.T) {
	w := newCallWorld(t)
	w.screen = true
	w.answer = func(rw http.ResponseWriter, _ *http.Request) { rw.WriteHeader(http.StatusNoContent) }
	out, err := w.run(t.Context(), "call", "DELETE", "/v1/x")
	if err != nil || out != "" {
		t.Errorf("it gives %q, %v", out, err)
	}
}
