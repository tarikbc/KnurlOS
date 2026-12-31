// Package words holds every text that a person reads, for the screens and for
// the command line.
package words

import (
	_ "embed"
	"encoding/json"
	"strings"
)

// JSON is the language file, for the web build.
//
//go:embed en.json
var JSON []byte

var texts = func() map[string]string {
	m := map[string]string{}
	if err := json.Unmarshal(JSON, &m); err != nil {
		panic("words/en.json: " + err.Error())
	}
	return m
}()

// T gives the text of a key. It replaces {name} with the value that comes after
// "name" in pairs. An unknown key gives the key itself.
func T(key string, pairs ...string) string {
	text, ok := texts[key]
	if !ok {
		return key
	}
	old := make([]string, len(pairs)&^1)
	for i := 0; i+1 < len(pairs); i += 2 {
		old[i], old[i+1] = "{"+pairs[i]+"}", pairs[i+1]
	}
	return strings.NewReplacer(old...).Replace(text)
}
