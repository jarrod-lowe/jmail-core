package links

import (
	"mime"
	"strings"
	"unicode"

	"github.com/jarrod-lowe/jmail-core/internal/kernel/intake"
)

// inPlace are the media types that a browser may open where it is. Nothing in them can run as a page's own script does.
// SVG and HTML can, so they are never here: whoever sent the file chose what is in it. S3 sends the type that the file was
// stored with, which is the one that is looked up here.
var inPlace = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true, "application/pdf": true,
}

// endings are for a file with no name, so that a computer knows what to open it with.
var endings = map[string]string{
	"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp", "image/svg+xml": ".svg",
	"application/pdf": ".pdf", "message/rfc822": ".eml", "text/plain": ".txt", "text/html": ".html",
}

// disposition is the header that says whether to open the file or to save it, and what it is called.
func disposition(f intake.NamedFile) string {
	kind := strings.ToLower(f.MediaType)
	how := "attachment"
	if inPlace[kind] {
		how = "inline"
	}
	name := safeName(f.Name)
	if name == "" {
		name = f.ID + endings[kind]
	}
	// It quotes what needs that, and writes what isn't ASCII as RFC 8187 says.
	return mime.FormatMediaType(how, map[string]string{"filename": name})
}

// safeName is the name without what a stranger could use to make it look like another, or to break out of the header or
// the folder. Marks that turn the direction of writing can show exe.jpg for what ends in .exe.
func safeName(name string) string {
	name = strings.Map(func(r rune) rune {
		switch {
		case r == '/' || r == '\\':
			return '_'
		case r == unicode.ReplacementChar, unicode.In(r, unicode.Cc, unicode.Zl, unicode.Zp, unicode.Bidi_Control):
			return -1
		}
		return r
	}, name)
	return strings.TrimSpace(name)
}
