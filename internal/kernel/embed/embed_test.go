package embed

import (
	"reflect"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/jarrod-lowe/jmail-core/internal/titantest"
)

func embedAll(t *testing.T, fake *titantest.Titan, texts ...string) (Vectors, error) {
	t.Helper()
	got, err := Texts(t.Context(), bedrockruntime.NewFromConfig(fake.Config()), titantest.Model, texts)
	if err != nil && strings.Contains(err.Error(), "secret") {
		t.Errorf("the error has what AWS said: %v", err)
	}
	return got, err
}

func TestEachTextHasItsVector(t *testing.T) {
	fake := titantest.New(t)
	texts := make([]string, 30)
	for i := range texts {
		texts[i] = strings.Repeat("a", i+1)
	}
	got, err := embedAll(t, fake, texts...)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Of) != len(texts) || got.Tokens != 30*31/2 {
		t.Fatalf("there are %d vectors, from %d tokens", len(got.Of), got.Tokens)
	}
	for i, text := range texts {
		if !reflect.DeepEqual(got.Of[i], titantest.Vector(text)) {
			t.Errorf("text %d has another's vector", i)
		}
	}
	if most := fake.MostAtOnce(); most > atOnce {
		t.Errorf("it asked %d at once", most)
	}
}

// Titan takes no empty text, and every message has a vector.
func TestATextThatSaysNothing(t *testing.T) {
	fake := titantest.New(t)
	if _, err := embedAll(t, fake, ""); err != nil || !reflect.DeepEqual(fake.Texts(), []string{" "}) {
		t.Errorf("it asked for %q, with the error %v", fake.Texts(), err)
	}
}

// In some scripts a character is more than one token.
func TestATextWithTooManyTokensIsHalved(t *testing.T) {
	fake := titantest.New(t)
	fake.MaxTokens = 1000
	text := strings.Repeat("語", 3999)
	got, err := embedAll(t, fake, text)
	if err != nil || !reflect.DeepEqual(got.Of[0], titantest.Vector(strings.Repeat("語", 999))) || got.Tokens != 999 {
		t.Errorf("it isn't of the first quarter, or the error is %v", err)
	}
	if n := len(fake.Texts()); n != 3 {
		t.Errorf("it asked %d times", n)
	}
	// So that a fault that only looks like too many tokens doesn't leave next to nothing.
	fake = titantest.New(t)
	fake.MaxTokens = 300
	if _, err := embedAll(t, fake, text); err == nil {
		t.Error("there is no error for a text that never fits")
	}
	for _, sent := range fake.Texts() {
		if n := len([]rune(sent)); n < minLength {
			t.Errorf("it sent only %d characters", n)
		}
	}
}

func TestAVeryLongTextIsCutFirst(t *testing.T) {
	fake := titantest.New(t)
	fake.MaxTokens = 50_000
	if _, err := embedAll(t, fake, strings.Repeat("é", 60_000)); err != nil {
		t.Fatal(err)
	}
	if got := fake.Texts(); len(got) != 1 || len([]rune(got[0])) != maxLength {
		t.Errorf("it sent %d texts", len(got))
	}
}

func TestTitanRefuses(t *testing.T) {
	for _, code := range []string{"ValidationException", "AccessDeniedException", "ThrottlingException"} {
		fake := titantest.New(t)
		fake.Refuse = func(text string) string {
			if text == "b" {
				return code
			}
			return ""
		}
		if _, err := embedAll(t, fake, "a", "b", "c"); err == nil || !strings.Contains(err.Error(), code) {
			t.Errorf("%s: the error is %v", code, err)
		}
		for _, text := range fake.Texts() {
			if len(text) > 1 {
				t.Errorf("%s: it sent %q", code, text)
			}
		}
	}
}
