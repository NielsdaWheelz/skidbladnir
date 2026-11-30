package catalog

import (
	_ "embed"
	"encoding/csv"
	"regexp"
	"slices"
	"strings"
)

var characterKeyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*(?:\.[a-z0-9][a-z0-9-]*)+$`)

// Entry is one Dvergatal character.
type Entry struct {
	Key         string
	DisplayName string
}

//go:embed characters.csv
var encoded string

// characters is the append-only Dvergatal in file order; normalization and
// creation select by that order. Keys are unique dotted lowercase tokens, so
// inventory's token grammar admits them.
var characters, byKey = decode()

// decode admits the embedded file. Nothing else checks it, so a malformed file
// fails every command at start instead of reaching tmux options or checkpoints.
func decode() ([]Entry, map[string]Entry) {
	rows, err := csv.NewReader(strings.NewReader(encoded)).ReadAll()
	if err != nil || len(rows) < 2 || !slices.Equal(rows[0], []string{"key", "displayName", "tradition", "work", "locus"}) {
		panic("character catalogue is undecodable or empty") // justify-defect: the file is a build input.
	}
	entries := make([]Entry, 0, len(rows)-1)
	keyed := make(map[string]Entry, len(rows)-1)
	for _, row := range rows[1:] {
		character := Entry{Key: row[0], DisplayName: row[1]}
		if _, duplicate := keyed[character.Key]; duplicate || !characterKeyPattern.MatchString(character.Key) {
			panic("character catalogue key is invalid or duplicated") // justify-defect: the file is a build input.
		}
		entries = append(entries, character)
		keyed[character.Key] = character
	}
	return entries, keyed
}

// Characters returns the shared catalogue in file order; callers never modify it.
func Characters() []Entry { return characters }

func Character(key string) (Entry, bool) {
	character, found := byKey[key]
	return character, found
}
