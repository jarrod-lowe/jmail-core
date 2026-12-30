package contract

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// parsers has, for each kind of document, what reads it. again parses, and then checks that what was
// parsed is valid when it is written again, and unchanged.
var parsers = map[string]func(t *testing.T, data []byte) error{
	"envelope": func(t *testing.T, data []byte) error {
		e, err := ParseEnvelope(data)
		return again(t, e, err, Envelope.Validate, ParseEnvelope)
	},
	"content": func(t *testing.T, data []byte) error {
		c, err := ParseContent(data)
		return again(t, c, err, Content.Validate, ParseContent)
	},
	"manifest": func(t *testing.T, data []byte) error {
		m, err := ParseManifest(data)
		return again(t, m, err, Manifest.Validate, ParseManifest)
	},
}

func again[T any](t *testing.T, v T, err error, validate func(T) error, parse func([]byte) (T, error)) error {
	t.Helper()
	if err != nil {
		var zero T
		if !reflect.DeepEqual(v, zero) {
			t.Error("a refused document gave a value too")
		}
		return err
	}
	if err := validate(v); err != nil {
		t.Errorf("it was parsed, and then Validate refused it: %v", err)
	}
	written, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	second, err := parse(written)
	if err != nil {
		t.Fatal(err)
	}
	rewritten, err := json.Marshal(second)
	if err != nil {
		t.Fatal(err)
	}
	if !sameJSON(t, written, rewritten) {
		t.Errorf("it changed when written and read:\n%s\n%s", written, rewritten)
	}
	return nil
}

func sameJSON(t *testing.T, a, b []byte) bool {
	t.Helper()
	var x, y any
	if err := errors.Join(json.Unmarshal(a, &x), json.Unmarshal(b, &y)); err != nil {
		t.Fatal(err)
	}
	return reflect.DeepEqual(x, y)
}

func samples(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("testdata", dir, "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no samples in %s: %v", dir, err)
	}
	found := map[string][]byte{}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		found[strings.TrimSuffix(filepath.Base(file), ".json")] = data
	}
	return found
}

func TestGoodSamples(t *testing.T) {
	for kind, parse := range parsers {
		for name, data := range samples(t, kind+"/good") {
			t.Run(kind+"/"+name, func(t *testing.T) {
				if err := parse(t, data); err != nil {
					t.Error(err)
				}
			})
		}
	}
}

// Each bad sample breaks one thing, and testdata/<kind>/bad.json says which.
func TestBadSamples(t *testing.T) {
	for kind, parse := range parsers {
		data, err := os.ReadFile(filepath.Join("testdata", kind, "bad.json"))
		if err != nil {
			t.Fatal(err)
		}
		var expected map[string]Error
		if err := json.Unmarshal(data, &expected, json.MatchCaseInsensitiveNames(true)); err != nil {
			t.Fatal(err)
		}
		found := samples(t, kind+"/bad")
		for name := range expected {
			if found[name] == nil {
				t.Errorf("%s/bad.json has %s, and there is no such sample", kind, name)
			}
		}
		for name, data := range found {
			t.Run(kind+"/"+name, func(t *testing.T) {
				want, ok := expected[name]
				if !ok {
					t.Fatalf("%s/bad.json does not say what is wrong with it", kind)
				}
				wantError(t, parse(t, data), want.Path, want.Rule)
			})
		}
	}
}

func wantError(t *testing.T, err error, path, rule string) {
	t.Helper()
	var broken *Error
	if !errors.As(err, &broken) {
		t.Fatalf("got %v, want an *Error for %q at %q", err, rule, path)
	}
	if broken.Path != path || broken.Rule != rule {
		t.Errorf("got %q at %q, want %q at %q", broken.Rule, broken.Path, rule, path)
	}
}

func TestFullSampleFillsTheTypes(t *testing.T) {
	e, err := ParseEnvelope(samples(t, "envelope/good")["full"])
	if err != nil {
		t.Fatal(err)
	}
	c, err := ParseContent(samples(t, "content/good")["full"])
	if err != nil {
		t.Fatal(err)
	}
	if !e.SortAt.Equal(time.Date(2026, 12, 26, 8, 20, 0, 0, time.UTC)) || e.Participants[0].Address.Value != "builds@ci.example.com" ||
		e.Threading.Weak.WithinDays != 30 || e.About.State != StateBad || e.Variables["attempt"] != 2.0 ||
		e.Variables[VariableSuspect] != false || e.Files[3].Role != FileBody {
		t.Errorf("the envelope was not read as it is written: %+v", e)
	}
	if !sameJSON(t, c.Detail, []byte(`{"build":12,"steps":["lint","test"],"finished":null}`)) || c.Text.Subject != "Build 12 failed" {
		t.Errorf("the content was not read as it is written: %+v", c)
	}
}

func goodEnvelope() Envelope {
	return Envelope{
		ContractVersion: Version, DedupeKey: "k", DeliveryID: "d", Direction: DirectionIn,
		SortAt: time.Date(2026, 12, 26, 8, 20, 0, 0, time.UTC), SenderVerified: VerifiedUnknown,
		Content: ContentRef{File: "content", SHA256: strings.Repeat("0a", 32)},
	}
}

func goodContent() Content { return Content{ContractVersion: Version} }

// Each limit is tried at its most, which passes, and one over, which fails. The text is a letter of
// two bytes where any is allowed, as a limit counts characters.
func TestLimits(t *testing.T) {
	text := func(n int) string { return strings.Repeat("ā", n) }
	list := func(n int) []string {
		s := make([]string, n)
		for i := range s {
			s[i] = "x" + strconv.Itoa(i)
		}
		return s
	}
	from := func(e *Envelope) *Participant {
		e.Participants = []Participant{{Role: RoleFrom, Address: Address{Kind: "sample", Value: "a"}}}
		return &e.Participants[0]
	}
	about := func(e *Envelope) *About {
		e.About = &About{Key: "k", Name: "n", State: StateNone}
		return e.About
	}
	weak := func(e *Envelope) *Weak {
		e.Threading.Weak = &Weak{Key: "k", WithinDays: 1}
		return e.Threading.Weak
	}
	for _, limit := range []struct {
		path, rule string
		most       int
		set        func(e *Envelope, n int)
	}{
		{"/dedupeKey", "maxLength 512", 512, func(e *Envelope, n int) { e.DedupeKey = text(n) }},
		{"/deliveryId", "maxLength 256", 256, func(e *Envelope, n int) { e.DeliveryID = text(n) }},
		{"/title", "maxLength 1000", 1000, func(e *Envelope, n int) { e.Title = text(n) }},
		{"/preview", "maxLength 500", 500, func(e *Envelope, n int) { e.Preview = text(n) }},
		{"/participants", "maxItems 1000", 1000, func(e *Envelope, n int) {
			from(e)
			for len(e.Participants) < n {
				e.Participants = append(e.Participants, Participant{Role: RoleTo, Address: Address{Kind: "sample", Value: "b"}})
			}
		}},
		{"/participants/0/address/kind", "pattern ^[a-z][a-zA-Z0-9]{0,31}$", 32, func(e *Envelope, n int) { from(e).Address.Kind = strings.Repeat("k", n) }},
		{"/participants/0/address/value", "maxLength 1000", 1000, func(e *Envelope, n int) { from(e).Address.Value = text(n) }},
		{"/participants/0/name", "maxLength 500", 500, func(e *Envelope, n int) { from(e).Name = text(n) }},
		{"/participants/0/domains", "maxItems 127", 127, func(e *Envelope, n int) { from(e).Domains = list(n) }},
		{"/participants/0/domains/0", "maxLength 253", 253, func(e *Envelope, n int) { from(e).Domains = []string{text(n)} }},
		{"/deliveredTo", "maxItems 100", 100, func(e *Envelope, n int) { e.DeliveredTo = list(n) }},
		{"/deliveredTo/0", "maxLength 1000", 1000, func(e *Envelope, n int) { e.DeliveredTo = []string{text(n)} }},
		{"/threading/own", "maxLength 1000", 1000, func(e *Envelope, n int) { e.Threading.Own = text(n) }},
		{"/threading/joins", "maxItems 10", 10, func(e *Envelope, n int) { e.Threading.Joins = list(n) }},
		{"/threading/joins/0", "maxLength 1000", 1000, func(e *Envelope, n int) { e.Threading.Joins = []string{text(n)} }},
		{"/threading/weak/key", "maxLength 1000", 1000, func(e *Envelope, n int) { weak(e).Key = text(n) }},
		{"/threading/weak/withinDays", "maximum 365", 365, func(e *Envelope, n int) { weak(e).WithinDays = n }},
		{"/about/key", "maxLength 1000", 1000, func(e *Envelope, n int) { about(e).Key = text(n) }},
		{"/about/name", "maxLength 500", 500, func(e *Envelope, n int) { about(e).Name = text(n) }},
		{"/about/says", "maxLength 200", 200, func(e *Envelope, n int) { about(e).Says = text(n) }},
		{"/about/link", "maxLength 2048", 2048, func(e *Envelope, n int) { about(e).Link = "https://" + strings.Repeat("a", n-8) }},
		{"/variables/x", "maxLength 500", 500, func(e *Envelope, n int) { e.Variables = map[string]any{"x": text(n)} }},
		{"/variables", "propertyNames pattern ^[a-z][a-zA-Z0-9_]{0,63}$", 64, func(e *Envelope, n int) { e.Variables = map[string]any{strings.Repeat("v", n): 1} }},
		{"/variables", "at most 20 besides suspect and automatic", 20, func(e *Envelope, n int) {
			e.Variables = map[string]any{VariableSuspect: true}
			for _, name := range list(n) {
				e.Variables[name] = true
			}
		}},
		{"/variables", "maxProperties 22", 22, func(e *Envelope, n int) {
			e.Variables = map[string]any{VariableSuspect: true, VariableAutomatic: true}
			for _, name := range list(n - 2) {
				e.Variables[name] = true
			}
		}},
		{"/hints/canary", "maxLength 200", 200, func(e *Envelope, n int) { e.Hints.Canary = text(n) }},
		{"/files", "maxItems 1000", 1000, func(e *Envelope, n int) {
			for _, id := range list(n) {
				e.Files = append(e.Files, File{ID: id, Role: FileAttachment})
			}
		}},
		{"/files/0/id", "pattern ^[A-Za-z0-9_-]{1,64}$", 64, func(e *Envelope, n int) { e.Files = []File{{ID: strings.Repeat("f", n), Role: FileRaw}} }},
		{"/files/0/name", "maxLength 500", 500, func(e *Envelope, n int) { e.Files = []File{{ID: "f", Role: FileRaw, Name: text(n)}} }},
		{"/content/file", "pattern ^[A-Za-z0-9_-]{1,64}$", 64, func(e *Envelope, n int) { e.Content.File = strings.Repeat("f", n) }},
		{"/content/sha256", "pattern ^[0-9a-f]{64}$", 64, func(e *Envelope, n int) { e.Content.SHA256 = strings.Repeat("0", n) }},
	} {
		t.Run(limit.path+" "+limit.rule, func(t *testing.T) {
			e := goodEnvelope()
			limit.set(&e, limit.most)
			if err := e.Validate(); err != nil {
				t.Errorf("at the limit: %v", err)
			}
			e = goodEnvelope()
			limit.set(&e, limit.most+1)
			wantError(t, e.Validate(), limit.path, limit.rule)
		})
	}
	t.Run("detailSchema", func(t *testing.T) {
		c := goodContent()
		c.Detail = []byte(`{}`)
		c.DetailSchema = strings.Repeat("s", 62) + "/1"
		if err := c.Validate(); err != nil {
			t.Error(err)
		}
		c.DetailSchema += "0"
		wantError(t, c.Validate(), "/detailSchema", "maxLength 64")
	})
}

func TestSize(t *testing.T) {
	fill := func(small []byte, most int) []byte {
		return append(small, strings.Repeat(" ", most-len(small))...)
	}
	envelope, err := json.Marshal(goodEnvelope())
	if err != nil {
		t.Fatal(err)
	}
	content, err := json.Marshal(goodContent())
	if err != nil {
		t.Fatal(err)
	}
	manifest := samples(t, "manifest/good")["minimal"]
	envelope, content, manifest = fill(envelope, 1_000_000), fill(content, 1_000_000), fill(manifest, 256_000)
	if _, err := ParseEnvelope(envelope); err != nil {
		t.Error(err)
	}
	if _, err := ParseContent(content); err != nil {
		t.Error(err)
	}
	if _, err := ParseManifest(manifest); err != nil {
		t.Error(err)
	}
	_, err = ParseManifest(append(manifest, ' '))
	wantError(t, err, "", "at most 256000 bytes")
	_, err = ParseEnvelope(append(envelope, ' '))
	wantError(t, err, "", "at most 1000000 bytes")
	_, err = ParseContent(append(content, ' '))
	wantError(t, err, "", "at most 1000000 bytes")
	c := goodContent()
	c.Text.Full = strings.Repeat("x", 1_000_000)
	wantError(t, c.Validate(), "", "at most 1000000 bytes")
}

func TestValidateRefusesWhatCannotBeWritten(t *testing.T) {
	e := goodEnvelope()
	e.SortAt = e.SortAt.In(time.FixedZone("NZDT", 13*60*60))
	var broken *Error
	if err := e.Validate(); !errors.As(err, &broken) || broken.Path != "/sortAt" {
		t.Errorf("a time that is not in UTC gave %v", err)
	}
	wantError(t, Envelope{}.Validate(), "/contractVersion", "const 1")
	for name, value := range map[string]any{"NaN": math.NaN(), "a channel": make(chan int), "bad UTF-8": "secret\xff"} {
		e := goodEnvelope()
		e.Variables = map[string]any{"x": value}
		if err := e.Validate(); !errors.As(err, &broken) || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s gave %v", name, err)
		}
	}
}

// An error goes in a log, and a message's content must not.
func TestErrorsNeverSayTheValue(t *testing.T) {
	good := string(samples(t, "envelope/good")["full"])
	for _, change := range []struct{ old, new string }{
		{`"Build 12 failed"`, `"SECRET` + strings.Repeat("x", 1000) + `"`},
		{`"Build 12 failed"`, `"SECRET\ud800"`},
		{`"Build 12 failed"`, "\"SECRET\xff\""},
		{`"Build 12 failed"`, `SECRET`},
		{`"Build 12 failed"`, `"SECRET`},
		{`"Build 12 failed"`, `{"SECRET": 1, "SECRET": 2}`},
		{`"2026-12-26T08:20:00Z"`, `"SECRET"`},
		{`"direction": "in"`, `"direction": "SECRET"`},
		{`"list": "builds"`, `"SECRET name": "builds"`},
		{`"list": "builds"`, `"list": ["SECRET"]`},
		{`"list": "builds"`, `"list": 7e777`},
		{`"withinDays": 30`, `"withinDays": 30.0`},
		{`"canary": "canary-1"`, `"canary": {"SECRET": 1}`},
	} {
		data := strings.Replace(good, change.old, change.new, 1)
		if data == good {
			t.Fatalf("the sample has no %s", change.old)
		}
		_, err := ParseEnvelope([]byte(data))
		var broken *Error
		if !errors.As(err, &broken) {
			t.Errorf("%.40s gave %v, not an *Error", change.new, err)
			continue
		}
		for _, secret := range []string{"SECRET", "777", "30"} {
			if strings.Contains(err.Error(), secret) {
				t.Errorf("the error says the value: %v", err)
			}
		}
	}
}

func FuzzParse(f *testing.F) {
	for kind := range parsers {
		for _, group := range []string{"/good", "/bad"} {
			files, _ := filepath.Glob(filepath.Join("testdata", kind+group, "*.json"))
			for _, file := range files {
				data, err := os.ReadFile(file)
				if err != nil {
					f.Fatal(err)
				}
				f.Add(data)
			}
		}
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		for _, parse := range parsers {
			_ = parse(t, data)
		}
	})
}

// TestNumbersThatNobodyReads has numbers too big for a float64 where core reads nothing, so they are no
// concern of ours.
func TestNumbersThatNobodyReads(t *testing.T) {
	const detail = `{"n":[1e400,-1e400]}`
	content, err := ParseContent([]byte(`{"contractVersion":1,"new":1e400,"display":{"text":""},"text":{"body":"","full":""},` +
		`"detailSchema":"sample/1","detail":` + detail + `}`))
	if err != nil {
		t.Fatal(err)
	}
	if string(content.Detail) != detail {
		t.Errorf("detail is now %s", content.Detail)
	}
	if err := content.Validate(); err != nil {
		t.Error(err)
	}

	const envelope = `{"contractVersion":1,"dedupeKey":"d","deliveryId":"d","direction":"in","sortAt":"2026-12-26T08:20:00Z",` +
		`"senderVerified":"yes","content":{"file":"content","sha256":"%s"},%s}`
	hash := strings.Repeat("0a", 32)
	if _, err := ParseEnvelope(fmt.Appendf(nil, envelope, hash, `"new":{"n":1e400}`)); err != nil {
		t.Error(err)
	}
	for _, read := range []string{`"variables":{"n":1e400}`, `"threading":{"weak":{"key":"k","withinDays":1e400}}`} {
		if _, err := ParseEnvelope(fmt.Appendf(nil, envelope, hash, read)); err == nil {
			t.Errorf("%s was accepted, and it can't be read", read)
		}
	}
}
