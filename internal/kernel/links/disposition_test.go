package links

import (
	"mime"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/kernel/intake"
)

func TestDisposition(t *testing.T) {
	for _, tc := range []struct{ kind, name, want string }{
		{"image/png", "a.png", `inline; filename=a.png`},
		{"IMAGE/JPEG", "a.jpg", `inline; filename=a.jpg`},
		{"image/gif", "a.gif", `inline; filename=a.gif`},
		{"image/webp", "a.webp", `inline; filename=a.webp`},
		{"application/pdf", "my bill.pdf", `inline; filename="my bill.pdf"`},
		{"image/svg+xml", "a.svg", `attachment; filename=a.svg`},
		{"text/html", "a.html", `attachment; filename=a.html`},
		{"application/xhtml+xml", "a.png", `attachment; filename=a.png`},
		{"text/plain", "", `attachment; filename=p1.txt`},
		{"message/rfc822", "", `attachment; filename=p1.eml`},
		{"application/x-made-up", " \n", `attachment; filename=p1`},
		{"text/plain", `a"; filename=b.exe`, `attachment; filename="a\"; filename=b.exe"`},
		{"text/plain", "a\r\nSet-Cookie: b", `attachment; filename="aSet-Cookie: b"`},
		{"text/plain", "../a\\b", `attachment; filename=.._a_b`},
		{"text/plain", "caf\u00e9 \u202egpj.exe", `attachment; filename*=utf-8''caf%C3%A9%20gpj.exe`},
		{"text/plain", "a\xffb", `attachment; filename=ab`},
	} {
		got := disposition(intake.NamedFile{File: intake.File{ID: "p1", MediaType: tc.kind}, Name: tc.name})
		if got != tc.want {
			t.Errorf("%s %q: it is %s", tc.kind, tc.name, got)
		}
		if _, _, err := mime.ParseMediaType(got); err != nil {
			t.Errorf("%q: it can't be read: %v", tc.name, err)
		}
	}
}
