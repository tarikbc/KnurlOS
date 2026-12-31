package words_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/tarikbc/KnurlOS/words"
)

func TestTReplacesValues(t *testing.T) {
	want := "Too many wrong tries. Wait 30 seconds, then try again."
	if got := words.T("signin.wait", "time", "30 seconds"); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// A value from a person must stay as it is, also if it looks like a place for another value.
func TestTDoesNotReplaceInsideValues(t *testing.T) {
	want := "Hello, {name}{time}"
	if got := words.T("in.title", "name", "{name}{time}", "time", "x"); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestUnknownKeyShowsItself(t *testing.T) {
	if got := words.T("no.such"); got != "no.such" {
		t.Fatalf("got %q", got)
	}
}

func TestEveryWordIsPlain(t *testing.T) {
	var all map[string]string
	if err := json.Unmarshal(words.JSON, &all); err != nil {
		t.Fatal(err)
	}
	if len(all) < 30 {
		t.Fatalf("only %d texts", len(all))
	}
	for key, text := range all {
		if strings.TrimSpace(text) == "" {
			t.Errorf("%s is empty", key)
		}
		for _, bad := range []string{"—", "–", "TODO", "...", "  "} {
			if strings.Contains(text, bad) {
				t.Errorf("%s has %q in it: %q", key, bad, text)
			}
		}
		if strings.Count(text, "{") != strings.Count(text, "}") {
			t.Errorf("%s: a { without its }: %q", key, text)
		}
	}
}
