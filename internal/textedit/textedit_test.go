// temporary: deleted at the end of the desktop-polish cut (D13)
package textedit_test

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
)

// A spelling is the bytes a chord may reach skid as, through ghostty and the
// compositor's tmux, and the string ultraviolet decodes them to.
type spelling struct{ bytes, spelled string }

// keymap covers every row of the plan's field keymap in both modes. Each
// spelling runs from start after the before ops; "ignored" marks an
// unclaimed chord.
var keymap = []struct {
	intent      string
	keys        []spelling
	before      []string
	start       string
	line, lines string
}{
	{"type", []spelling{{"x", "x"}}, nil, "ab|c", "abx|c", "abx|c"},
	{"type shifted", []spelling{{"X", "X"}, {"\x1b[120;2u", "X"}}, nil, "ab|c", "abX|c", "abX|c"},
	{"type space", []spelling{{" ", "space"}}, nil, "ab|c", "ab |c", "ab |c"},
	{"type over a selection", []spelling{{"x", "x"}}, nil, "a^bc|d", "ax|d", "ax|d"},
	{"grapheme left", []spelling{{"\x1b[D", "left"}, {"\x1bOD", "left"}}, nil, "ab|c", "a|bc", "a|bc"},
	{"grapheme right", []spelling{{"\x1b[C", "right"}, {"\x1bOC", "right"}}, nil, "ab|c", "abc|", "abc|"},
	{"word left", []spelling{{"\x1bb", "alt+b"}, {"\x1b[98;3u", "alt+b"}, {"\x1b[1;3D", "alt+left"}, {"\x1b[1;5D", "ctrl+left"}},
		nil, "foo bar|", "foo |bar", "foo |bar"},
	{"word right", []spelling{{"\x1bf", "alt+f"}, {"\x1b[102;3u", "alt+f"}, {"\x1b[1;3C", "alt+right"}, {"\x1b[1;5C", "ctrl+right"}},
		nil, "|foo bar", "foo| bar", "foo| bar"},
	{"row start", []spelling{{"\x01", "ctrl+a"}, {"\x1b[97;5u", "ctrl+a"}, {"\x1b[H", "home"}, {"\x1b[1~", "home"}},
		nil, "abcdef|gh", "|abcdefgh", "abcd|efgh"},
	{"row end", []spelling{{"\x05", "ctrl+e"}, {"\x1b[101;5u", "ctrl+e"}, {"\x1b[F", "end"}, {"\x1b[4~", "end"}},
		nil, "a|bcdefgh", "abcdefgh|", "abcd}efgh"},
	{"row up", []spelling{{"\x1b[A", "up"}}, nil, "abcdef|gh", "abcdef|gh ignored", "ab|cdefgh"},
	{"row down", []spelling{{"\x1b[B", "down"}}, nil, "ab|cdefgh", "ab|cdefgh ignored", "abcdef|gh"},
	{"extend left", []spelling{{"\x1b[1;2D", "shift+left"}}, nil, "ab|c", "a|b^c", "a|b^c"},
	{"extend right", []spelling{{"\x1b[1;2C", "shift+right"}}, nil, "ab|c", "ab^c|", "ab^c|"},
	{"extend word left", []spelling{{"\x1bB", "alt+shift+b"}, {"\x1b[66;3u", "alt+B"}, {"\x1b[98;4u", "alt+shift+b"},
		{"\x1b[1;4D", "alt+shift+left"}, {"\x1b[1;6D", "ctrl+shift+left"}}, nil, "foo bar|", "foo |bar^", "foo |bar^"},
	{"extend word right", []spelling{{"\x1bF", "alt+shift+f"}, {"\x1b[70;3u", "alt+F"}, {"\x1b[1;4C", "alt+shift+right"},
		{"\x1b[1;6C", "ctrl+shift+right"}}, nil, "|foo bar", "^foo| bar", "^foo| bar"},
	{"extend row start", []spelling{{"\x1b[1;2H", "shift+home"}, {"\x1b[97;6u", "ctrl+shift+a"}, {"\x1b[65;5u", "ctrl+A"}},
		nil, "abcdef|gh", "|abcdef^gh", "abcd|ef^gh"},
	{"extend row end", []spelling{{"\x1b[1;2F", "shift+end"}, {"\x1b[101;6u", "ctrl+shift+e"}},
		nil, "a|bcdefgh", "a^bcdefgh|", "a^bcd}efgh"},
	{"extend up", []spelling{{"\x1b[1;2A", "shift+up"}}, nil, "abcdef|gh", "abcdef|gh ignored", "ab|cdef^gh"},
	{"extend down", []spelling{{"\x1b[1;2B", "shift+down"}}, nil, "ab|cdefgh", "ab|cdefgh ignored", "ab^cdef|gh"},
	{"delete back", []spelling{{"\x7f", "backspace"}, {"\x1b[127;2u", "shift+backspace"}}, nil, "ab|c", "a|c", "a|c"},
	{"delete forward", []spelling{{"\x1b[3~", "delete"}, {"\x04", "ctrl+d"}, {"\x1b[100;5u", "ctrl+d"}}, nil, "a|bc", "a|c", "a|c"},
	{"delete word back", []spelling{{"\x1b\x7f", "alt+backspace"}, {"\x1b[127;3u", "alt+backspace"}, {"\x08", "ctrl+h"},
		{"\x1b[104;5u", "ctrl+h"}, {"\x1b[127;5u", "ctrl+backspace"}}, nil, "foo bar|", "foo |", "foo |"},
	{"delete word forward", []spelling{{"\x1bd", "alt+d"}, {"\x1b[100;3u", "alt+d"}, {"\x1b[3;3~", "alt+delete"}},
		nil, "|foo bar", "| bar", "| bar"},
	{"delete back to whitespace", []spelling{{"\x17", "ctrl+w"}, {"\x1b[119;5u", "ctrl+w"}}, nil, "a src/foo.ts|", "a |", "a |"},
	{"kill to row start", []spelling{{"\x15", "ctrl+u"}, {"\x1b[117;5u", "ctrl+u"}}, nil, "abcdef|gh", "|gh", "abcd|gh"},
	{"kill to row end", []spelling{{"\x0b", "ctrl+k"}, {"\x1b[107;5u", "ctrl+k"}}, nil, "a|bcdefgh", "a|", "a|efgh"},
	{"yank", []spelling{{"\x19", "ctrl+y"}, {"\x1b[121;5u", "ctrl+y"}}, []string{"alt+backspace"}, "foo bar|", "foo bar|", "foo bar|"},
	{"undo", []spelling{{"\x1f", "ctrl+_"}, {"\x1b[95;5u", "ctrl+_"}, {"\x1b[47;5u", "ctrl+/"}, {"\x1b[45;5u", "ctrl+-"},
		{"\x1bz", "alt+z"}, {"\x1b[122;3u", "alt+z"}}, []string{"type x"}, "ab|", "ab|", "ab|"},
	{"redo", []spelling{{"\x1bZ", "alt+shift+z"}, {"\x1b[90;3u", "alt+Z"}, {"\x1b[122;4u", "alt+shift+z"}, {"\x1b[90;4u", "alt+shift+Z"}},
		[]string{"type x", "ctrl+_"}, "ab|", "abx|", "abx|"},
	{"copy", []spelling{{"\x1bc", "alt+c"}, {"\x1b[99;3u", "alt+c"}}, nil, "a^bc|d", "a^bc|d clip:bc", "a^bc|d clip:bc"},
	{"cut", []spelling{{"\x1bx", "alt+x"}, {"\x1b[120;3u", "alt+x"}}, nil, "a^bc|d", "a|d clip:bc", "a|d clip:bc"},
	{"newline", []spelling{{"\x1b[13;2u", "shift+enter"}, {"\n", "ctrl+j"}, {"\x1b[106;5u", "ctrl+j"}, {"\x1b\r", "alt+enter"},
		{"\x1b[13;3u", "alt+enter"}}, nil, "ab|c", "ab|c ignored", "ab\n|c"},
	{"owner's", []spelling{{"\x1b", "esc"}, {"\r", "enter"}, {"\t", "tab"}, {"\x1b[Z", "shift+tab"}, {"\x03", "ctrl+c"},
		{"\x07", "ctrl+g"}, {"\x0f", "ctrl+o"}, {"\x14", "ctrl+t"}, {"\x18", "ctrl+x"}, {"\x16", "ctrl+v"}, {"\x1bi", "alt+i"},
		{"\x1bs", "alt+s"}, {"\x1b[1;5A", "ctrl+up"}, {"\x1b[1;5F", "ctrl+end"}, {"\x1b[1;6F", "ctrl+shift+end"},
		{"\x1b[5~", "pgup"}, {"\x1bOP", "f1"}, {"\x00", "ctrl+space"}, {"\x1b[13;5u", "ctrl+enter"},
		// Shift extends motions only.
		{"\x1b[117;6u", "ctrl+shift+u"}, {"\x1b[3;2~", "shift+delete"}, {"\x1b[127;4u", "alt+shift+backspace"}},
		nil, "ab|c", "ab|c ignored", "ab|c ignored"},
}

func TestKeymap(t *testing.T) {
	for _, row := range keymap {
		for _, mode := range []textedit.Mode{textedit.Line, textedit.Lines} {
			want := row.line
			if mode == textedit.Lines {
				want = row.lines
			}
			for _, s := range row.keys {
				k := key(t, s.bytes)
				if k.String() != s.spelled {
					t.Errorf("%s: %q decodes to %q, want %q", row.intent, s.bytes, k.String(), s.spelled)
				}
				f := newField(t, mode, 4, row.start)
				for _, op := range row.before {
					f.do(op)
				}
				m, r := f.mem.Key(mode, f.doc, f.at, f.layout(s.spelled), k)
				_, ignored := r.(textedit.Ignored)
				if ignored != !textedit.Claims(mode, k) {
					t.Errorf("%s, mode %d: %q returns %T but Claims says %v", row.intent, mode, s.spelled, r, textedit.Claims(mode, k))
				}
				if ignored && !reflect.DeepEqual(m, f.mem) {
					t.Errorf("%s, mode %d: ignored %q changes the memory", row.intent, mode, s.spelled)
				}
				f.mem = m
				note := f.apply(r)
				if got := f.state() + note; got != want {
					t.Errorf("%s, mode %d, %q from %q: got %q, want %q", row.intent, mode, s.spelled, row.start, got, want)
				}
			}
		}
	}
}

var scripts = []struct {
	name  string
	mode  textedit.Mode
	width int
	start string
	steps [][2]string
}{
	{"src/utils/foo.ts is four words", textedit.Line, 0, "src/utils/foo.ts|", [][2]string{
		{"alt+b", "src/utils/foo.|ts"}, {"alt+b", "src/utils/|foo.ts"}, {"alt+b", "src/|utils/foo.ts"},
		{"alt+b", "|src/utils/foo.ts"}, {"alt+b", "|src/utils/foo.ts"},
		{"alt+f", "src|/utils/foo.ts"}, {"alt+f", "src/utils|/foo.ts"}, {"alt+f", "src/utils/foo|.ts"},
		{"alt+f", "src/utils/foo.ts|"},
	}},
	{"words take underscores and digits", textedit.Line, 0, "x a_1b|", [][2]string{{"alt+b", "x |a_1b"}, {"alt+f", "x a_1b|"}}},
	{"a word may start with a mark", textedit.Line, 0, "[x]́a|", [][2]string{{"alt+b", "[x]|́a"}}},
	{"chips are atoms", textedit.Lines, 20, "ab[x]cd|", [][2]string{
		{"alt+b", "ab[x]|cd"}, {"alt+b", "ab|[x]cd"}, {"alt+b", "|ab[x]cd"},
		{"alt+f", "ab|[x]cd"}, {"alt+f", "ab[x]|cd"},
		{"left", "ab|[x]cd"}, {"right", "ab[x]|cd"},
		{"backspace", "ab|cd"}, {"ctrl+_", "ab[x]|cd"},
		{"shift+left", "ab|[x]^cd"}, {"alt+c", "ab|[x]^cd clip:[x]"},
	}},
	{"punctuation before a chip", textedit.Line, 0, "a.[x]|", [][2]string{
		{"alt+b", "a.|[x]"}, {"alt+b", "|a.[x]"},
	}},
	{"ctrl+w takes chips and punctuation", textedit.Line, 0, "a b[x].c  |", [][2]string{
		{"ctrl+w", "a |"}, {"ctrl+w", "|"}, {"ctrl+y", "a b[x].c  |"},
	}},
	{"soft-wrap row ends", textedit.Lines, 4, "abc|defghij", [][2]string{
		{"ctrl+e", "abcd}efghij"}, {"ctrl+e", "abcd}efghij"}, {"ctrl+a", "|abcdefghij"},
		{"end", "abcd}efghij"}, {"right", "abcde|fghij"}, {"home", "abcd|efghij"},
		{"end", "abcdefgh}ij"}, {"down", "abcdefghij|"}, {"up", "abcdefgh}ij"}, {"up", "abcd}efghij"},
		{"left", "abc|defghij"},
	}},
	// The composer paints a space that meets a full row nowhere, in the next
	// row's first cell beside the atom after it. That row starts after it.
	{"a soft separator starts no row", textedit.Lines, 4, "ab|cd efgh", [][2]string{
		{"ctrl+e", "abcd} efgh"}, {"type x", "abcdx| efgh"}, {"ctrl+_", "abcd} efgh"},
		{"press 1,2", "abcd ef|gh"}, {"ctrl+a", "abcd |efgh"}, {"type x", "abcd x|efgh"}, {"ctrl+_", "abcd |efgh"},
		{"ctrl+u", "|efgh"}, {"ctrl+y", "abcd |efgh"}, {"ctrl+k", "abcd |"}, {"ctrl+a", "abcd |"}, {"ctrl+u", "|"},
	}},
	{"ctrl+u keeps a soft separator", textedit.Lines, 4, "abcd ef|gh", [][2]string{
		{"ctrl+u", "abcd |gh"}, {"ctrl+u", "|gh"}, {"ctrl+y", "abcd ef|gh"},
	}},
	{"a row start never passes the caret", textedit.Lines, 4, "|abcd efgh", [][2]string{
		{"down", "abcd |efgh"}, {"press 0,0", "|abcd efgh"}, {"press 1,0", "abcd |efgh"},
		{"left", "abcd| efgh"}, {"ctrl+a", "abcd| efgh"}, {"ctrl+u", "| efgh"},
	}},
	{"ctrl+u repeats across soft rows", textedit.Lines, 4, "abcdefg|hij", [][2]string{
		{"ctrl+u", "abcd|hij"}, {"ctrl+u", "|hij"}, {"ctrl+u", "|hij"}, {"ctrl+y", "abcdefg|hij"},
	}},
	{"ctrl+u repeats across hard rows", textedit.Lines, 10, "ab\ncd|", [][2]string{
		{"ctrl+u", "ab\n|"}, {"ctrl+u", "|"}, {"ctrl+y", "ab\ncd|"},
	}},
	// The end after a full row sits alone on the row below, as in the composer.
	{"ctrl+u from a row end", textedit.Lines, 4, "abcdefgh|", [][2]string{
		{"ctrl+a", "abcdefgh|"}, {"left", "abcdefg|h"}, {"ctrl+e", "abcdefgh}"},
		{"ctrl+u", "abcd|"}, {"ctrl+u", "|"},
	}},
	{"ctrl+k repeats across hard rows", textedit.Lines, 10, "|ab\ncd\nef", [][2]string{
		{"ctrl+k", "|\ncd\nef"}, {"ctrl+k", "|\nef"}, {"ctrl+k", "|"}, {"ctrl+k", "|"}, {"ctrl+y", "ab\ncd\nef|"},
	}},
	{"ctrl+k repeats across soft rows", textedit.Lines, 4, "a|bcdefgh", [][2]string{
		{"ctrl+k", "a|efgh"}, {"ctrl+k", "a|h"}, {"ctrl+y", "abcdefg|h"},
	}},
	{"ctrl+k at a soft row end", textedit.Lines, 4, "a|bcdefgh", [][2]string{
		{"ctrl+e", "abcd}efgh"}, {"ctrl+k", "abcd|"},
	}},
	{"ctrl+u and ctrl+k in a line", textedit.Line, 0, "ab|cd", [][2]string{
		{"ctrl+k", "ab|"}, {"ctrl+k", "ab|"}, {"ctrl+u", "|"}, {"ctrl+u", "|"}, {"ctrl+y", "ab|"},
	}},
	{"preferred column", textedit.Lines, 10, "abc|d\nef\nghij", [][2]string{
		{"down", "abcd\nef|\nghij"}, {"down", "abcd\nef\nghi|j"}, {"up", "abcd\nef|\nghij"}, {"up", "abc|d\nef\nghij"},
		{"left", "ab|cd\nef\nghij"}, {"down", "abcd\nef|\nghij"}, {"down", "abcd\nef\ngh|ij"},
	}},
	{"a copy ends a vertical run", textedit.Lines, 10, "abc|d\nef\nghij", [][2]string{
		{"shift+down", "abc^d\nef|\nghij"}, {"alt+c", "abc^d\nef|\nghij clip:d\nef"}, {"shift+down", "abc^d\nef\ngh|ij"},
	}},
	{"a press ends a vertical run", textedit.Lines, 10, "abc|d\nef\nghij", [][2]string{
		{"down", "abcd\nef|\nghij"}, {"press 0,1", "a|bcd\nef\nghij"}, {"down", "abcd\ne|f\nghij"},
	}},
	{"vertical edges", textedit.Lines, 10, "ab|cd\nef", [][2]string{
		{"up", "|abcd\nef"}, {"up", "|abcd\nef edge:up"}, {"down", "abcd\n|ef"},
		{"down", "abcd\nef|"}, {"down", "abcd\nef| edge:down"},
	}},
	{"only a bare caret meets an edge", textedit.Lines, 10, "ab|cd\nef", [][2]string{
		{"shift+up", "|ab^cd\nef"}, {"shift+up", "|ab^cd\nef"}, {"up", "|abcd\nef"}, {"up", "|abcd\nef edge:up"},
		{"shift+down", "^abcd\n|ef"}, {"shift+down", "^abcd\nef|"}, {"shift+down", "^abcd\nef|"},
		{"down", "abcd\nef|"}, {"down", "abcd\nef| edge:down"},
	}},
	{"press and drag", textedit.Lines, 4, "|abcdefghij", [][2]string{
		{"press 1,2", "abcdef|ghij"}, {"press 0,9", "abcd}efghij"}, {"press 2,9", "abcdefghij|"},
		{"press 9,0", "abcdefghij|"}, {"press -1,3", "|abcdefghij"}, {"press 1,1", "abcde|fghij"},
		{"drag 2,1", "abcde^fghi|j"}, {"drag 0,0", "|abcde^fghij"}, {"press 0,2", "ab|cdefghij"},
	}},
	{"press past a hard row end", textedit.Lines, 10, "ab\ncd|", [][2]string{{"press 0,5", "ab|\ncd"}}},
	{"press on a chip", textedit.Lines, 10, "|a[x]b", [][2]string{
		{"press 0,2", "a|[x]b"}, {"press 0,3", "a|[x]b"}, {"press 0,4", "a[x]|b"}, {"press 0,7", "a[x]b|"},
	}},
	{"left and right collapse a selection", textedit.Line, 0, "a^bc|d", [][2]string{
		{"left", "a|bcd"}, {"shift+right", "a^b|cd"}, {"shift+right", "a^bc|d"}, {"right", "abc|d"},
	}},
	{"right collapses a backward selection", textedit.Line, 0, "a|bc^d", [][2]string{{"right", "abc|d"}}},
	{"motions move from the near edge", textedit.Line, 0, "foo ^bar| baz", [][2]string{
		{"alt+f", "foo bar baz|"}, {"shift+left", "foo bar ba|z^"}, {"alt+b", "foo bar |baz"},
	}},
	{"rows collapse toward their motion", textedit.Lines, 4, "a^bcdef|gh", [][2]string{
		{"ctrl+a", "|abcdefgh"}, {"foreign a^bcdef|gh", "a^bcdef|gh"}, {"ctrl+e", "abcdefgh}"},
	}},
	{"word left collapses to the start", textedit.Line, 0, "foo ^bar baz|", [][2]string{{"alt+b", "|foo bar baz"}}},
	{"a collapse in place keeps End", textedit.Lines, 4, "abcdef|gh", [][2]string{
		{"shift+up", "ab|cdef^gh"}, {"ctrl+shift+e", "abcd}ef^gh"}, {"left", "abcd}efgh"},
		{"ctrl+a", "|abcdefgh"}, {"ctrl+shift+e", "^abcd}efgh"}, {"right", "abcd}efgh"},
	}},
	{"shift extends from the caret", textedit.Line, 0, "a^bc|d", [][2]string{{"shift+left", "a^b|cd"}}},
	{"plain deletes do not fill the kill slot", textedit.Line, 0, "a^bc|d", [][2]string{
		{"backspace", "a|d"}, {"ctrl+y", "a|d"},
	}},
	{"kill deletes put a selection in the kill slot", textedit.Line, 0, "a^bc|d", [][2]string{
		{"alt+backspace", "a|d"}, {"ctrl+y", "abc|d"},
	}},
	{"yank replaces a selection", textedit.Line, 0, "x foo|", [][2]string{
		{"alt+backspace", "x |"}, {"type ab", "x ab|"}, {"shift+left", "x a|b^"}, {"shift+left", "x |ab^"},
		{"ctrl+y", "x foo|"},
	}},
	{"copy and cut need a selection", textedit.Line, 0, "ab|c", [][2]string{{"alt+c", "ab|c"}, {"alt+x", "ab|c"}}},
	{"undo restores a cut selection", textedit.Line, 0, "a^bc|d", [][2]string{
		{"alt+x", "a|d clip:bc"}, {"ctrl+_", "a^bc|d"}, {"alt+shift+z", "a|d"},
	}},
	{"backward kills prepend", textedit.Line, 0, "foo bar baz|", [][2]string{
		{"alt+backspace", "foo bar |"}, {"alt+backspace", "foo |"}, {"ctrl+y", "foo bar baz|"},
	}},
	{"forward kills append", textedit.Line, 0, "|foo bar baz", [][2]string{
		{"alt+d", "| bar baz"}, {"alt+d", "| baz"}, {"ctrl+y", "foo bar| baz"},
	}},
	{"a motion ends a kill run", textedit.Line, 0, "foo bar baz|", [][2]string{
		{"alt+backspace", "foo bar |"}, {"left", "foo bar| "}, {"alt+backspace", "foo | "}, {"ctrl+y", "foo bar| "},
	}},
	{"yank twice", textedit.Line, 0, "foo|", [][2]string{
		{"ctrl+w", "|"}, {"ctrl+y", "foo|"}, {"ctrl+y", "foofoo|"},
	}},
	{"the kill slot survives a foreign change", textedit.Line, 0, "foo bar|", [][2]string{
		{"alt+backspace", "foo |"}, {"foreign zz|", "zz|"}, {"ctrl+y", "zzbar|"},
	}},
	{"a foreign change ends a kill run", textedit.Line, 0, "foo bar|", [][2]string{
		{"alt+backspace", "foo |"}, {"foreign x y|", "x y|"}, {"alt+backspace", "x |"}, {"ctrl+y", "x y|"},
	}},
	{"typing joins until a word ends", textedit.Line, 0, "|", [][2]string{
		{"type hello world", "hello world|"}, {"ctrl+_", "hello |"}, {"ctrl+_", "|"}, {"ctrl+_", "|"},
		{"alt+shift+z", "hello |"}, {"alt+shift+z", "hello world|"}, {"alt+shift+z", "hello world|"},
	}},
	{"spaces join the word before them", textedit.Line, 0, "|", [][2]string{
		{"type ab  cd", "ab  cd|"}, {"ctrl+_", "ab  |"}, {"ctrl+_", "|"},
	}},
	{"backspaces join", textedit.Line, 0, "abc|", [][2]string{
		{"backspace", "ab|"}, {"backspace", "a|"}, {"backspace", "|"}, {"ctrl+_", "abc|"},
	}},
	{"typing and backspace are separate steps", textedit.Line, 0, "|", [][2]string{
		{"type ab", "ab|"}, {"backspace", "a|"}, {"ctrl+_", "ab|"}, {"ctrl+_", "|"},
	}},
	{"a motion ends a typing run", textedit.Line, 0, "|", [][2]string{
		{"type ab", "ab|"}, {"left", "a|b"}, {"right", "ab|"}, {"type c", "abc|"}, {"ctrl+_", "ab|"}, {"ctrl+_", "|"},
	}},
	// An owner may route on Claims alone, so an owner's key changes nothing.
	{"an owner's key keeps a typing run", textedit.Line, 0, "|", [][2]string{
		{"type ab", "ab|"}, {"ctrl+o", "ab| ignored"}, {"type c", "abc|"}, {"ctrl+_", "|"},
	}},
	{"an owner's key keeps a kill run", textedit.Line, 0, "foo bar|", [][2]string{
		{"alt+backspace", "foo |"}, {"ctrl+o", "foo | ignored"}, {"alt+backspace", "|"}, {"ctrl+y", "foo bar|"},
	}},
	{"undo ends a typing run", textedit.Line, 0, "|", [][2]string{
		{"type ab cd", "ab cd|"}, {"ctrl+_", "ab |"}, {"type e", "ab e|"}, {"ctrl+_", "ab |"}, {"ctrl+_", "|"},
	}},
	{"a new edit drops redo", textedit.Line, 0, "|", [][2]string{
		{"type ab", "ab|"}, {"ctrl+_", "|"}, {"type x", "x|"}, {"alt+shift+z", "x|"},
	}},
	{"paste is its own step", textedit.Line, 0, "|", [][2]string{
		{"type a", "a|"}, {"paste bc", "abc|"}, {"type d", "abcd|"},
		{"ctrl+_", "abc|"}, {"ctrl+_", "a|"}, {"ctrl+_", "|"},
	}},
	{"a newline is a typed space", textedit.Lines, 20, "|", [][2]string{
		{"type ab", "ab|"}, {"shift+enter", "ab\n|"}, {"type cd", "ab\ncd|"}, {"ctrl+_", "ab\n|"}, {"ctrl+_", "|"},
	}},
	{"a line turns pasted breaks into spaces", textedit.Line, 0, "x|", [][2]string{
		{"paste a\nb\r\nc\rd[y]", "xa b c d[y]|"},
	}},
	{"lines spell pasted breaks as LF", textedit.Lines, 20, "x|", [][2]string{{"paste a\nb\r\nc\rd", "xa\nb\nc\nd|"}}},
	{"paste over a selection", textedit.Line, 0, "a^bc|d", [][2]string{{"paste x", "ax|d"}, {"ctrl+_", "a^bc|d"}}},
	{"an empty paste changes nothing", textedit.Line, 0, "|", [][2]string{
		{"type ab", "ab|"}, {"paste ", "ab|"}, {"shift+left", "a|b^"}, {"paste ", "a|b^"}, {"ctrl+_", "|"},
	}},
	{"clear is one undoable edit", textedit.Line, 0, "a|bc", [][2]string{
		{"clear", "|"}, {"ctrl+_", "abc|"}, {"clear", "|"}, {"clear", "|"},
	}},
	// FieldUndo.tla, no-guard trace: the other client commits, a conflict
	// adopts its draft, and undo must not erase what it wrote.
	{"a foreign draft survives undo", textedit.Line, 0, "|", [][2]string{
		{"type ab", "ab|"}, {"foreign XY|", "XY|"}, {"ctrl+_", "XY|"}, {"alt+shift+z", "XY|"},
	}},
	{"a foreign insert survives undo", textedit.Line, 0, "|", [][2]string{
		{"type ab", "ab|"}, {"foreign abX|", "abX|"}, {"ctrl+_", "abX|"},
	}},
	// FieldUndo.tla, no-join-guard trace: typing after a foreign change must
	// not extend a step recorded before it.
	{"typing after a foreign change starts a new step", textedit.Line, 0, "|", [][2]string{
		{"type a", "a|"}, {"foreign XYa|", "XYa|"}, {"type b", "XYab|"}, {"ctrl+_", "XYa|"}, {"ctrl+_", "XYa|"},
	}},
	{"a foreign change drops redo", textedit.Line, 0, "|", [][2]string{
		{"type ab", "ab|"}, {"ctrl+_", "|"}, {"foreign Z|", "Z|"}, {"alt+shift+z", "Z|"},
	}},
	// FieldUndo.tla, NoForeignRevive: a removal both writers made is
	// indistinguishable by value, so this view's undo restores it.
	{"a coincident removal may be restored", textedit.Line, 0, "abc|", [][2]string{
		{"backspace", "ab|"}, {"foreign ab|", "ab|"}, {"ctrl+_", "abc|"},
	}},
	// The insertion twin: value equality cannot tell another writer's
	// retyping from this view's own text, so undo takes it.
	{"a coincident insertion may be erased", textedit.Line, 0, "|", [][2]string{
		{"type fix", "fix|"}, {"foreign fix|", "fix|"}, {"ctrl+_", "|"},
	}},
	{"a foreign change collapses the selection", textedit.Line, 0, "a^bc|d", [][2]string{
		{"alt+c", "a^bc|d clip:bc"}, {"foreign a^bc|dX", "a^bc|dX"}, {"shift+right", "abc^d|X"},
	}},
	// Every result stays canonical: text that joins across a seam re-clusters,
	// and the caret lands where the composer's own count puts it.
	{"a typed mark joins its consonant", textedit.Line, 0, "क|ख", [][2]string{
		{"type ि", "कि|ख"}, {"left", "|किख"}, {"right", "कि|ख"}, {"backspace", "|ख"}, {"ctrl+_", "कि|ख"},
		{"ctrl+_", "क|ख"},
	}},
	{"a pasted mark joins its letter", textedit.Line, 0, "e|xyz", [][2]string{
		{"paste \u0301", "e\u0301|xyz"}, {"type q", "e\u0301q|xyz"}, {"ctrl+_", "e\u0301|xyz"}, {"ctrl+_", "e|xyz"},
	}},
	{"a pasted modifier joins its emoji", textedit.Line, 0, "👍|xyz", [][2]string{{"paste 🏽", "👍🏽|xyz"}}},
	{"a pasted LF joins a CR", textedit.Lines, 20, "a\r|xyz", [][2]string{{"paste \nb", "a\r\nb|xyz"}}},
	{"a mark after a chip joins typed text", textedit.Line, 0, "[x]|\u0301y", [][2]string{{"type e", "[x]e\u0301|y"}}},
	{"a delete joins the flags beside it", textedit.Line, 0, "🇺x|🇸", [][2]string{
		{"backspace", "🇺🇸|"}, {"ctrl+_", "🇺x|🇸"},
	}},
	{"a delete joins CR and LF", textedit.Lines, 20, "\rx|\n", [][2]string{{"backspace", "\r\n|"}}},
	{"a flag re-pairs the flags after it", textedit.Line, 0, "a|🇺🇸🇫🇷", [][2]string{
		{"paste 🇩", "a🇩🇺|🇸🇫🇷"}, {"ctrl+_", "a|🇺🇸🇫🇷"},
	}},
	// A break or the end after a full row has a row of its own, as the
	// composer lays them out.
	{"a break after a full row", textedit.Lines, 4, "a|bcd\nef", [][2]string{
		{"ctrl+e", "abcd}\nef"}, {"ctrl+k", "abcd|ef"}, {"ctrl+_", "abcd}\nef"},
		{"down", "abcd|\nef"}, {"down", "abcd\nef|"}, {"up", "abcd|\nef"}, {"up", "abcd}\nef"},
		{"down", "abcd|\nef"}, {"ctrl+k", "abcd|"},
	}},
	{"the end after a full row", textedit.Lines, 4, "a|bcd", [][2]string{
		{"ctrl+e", "abcd}"}, {"ctrl+k", "abcd}"}, {"down", "abcd|"}, {"up", "abcd}"},
		{"down", "abcd|"}, {"down", "abcd| edge:down"}, {"ctrl+u", "|"},
	}},
	{"a lone CR is no break", textedit.Lines, 4, "a|bc\rdefg", [][2]string{
		{"ctrl+e", "abc\r}defg"}, {"ctrl+k", "abc\r|"},
	}},
	{"undo of joined typing is minimal", textedit.Line, 0, "a^क🏽|b", [][2]string{
		{"type क", "aक|b"}, {"type 🏽", "aक🏽|b"}, {"type क", "aक🏽क|b"}, {"type \u0301", "aक🏽क\u0301|b"},
		{"ctrl+_", "a^क🏽|b"}, {"alt+shift+z", "aक🏽क\u0301|b"},
	}},
	{"typing a selection's last atom keeps it", textedit.Line, 0, "a^bc|d", [][2]string{
		{"type c", "ac|d"}, {"ctrl+_", "a^bc|d"}, {"alt+shift+z", "ac|d"},
	}},
	{"pasting a chip over itself keeps it", textedit.Line, 0, "a^[y]b|c", [][2]string{
		{"paste [y]", "a[y]|c"}, {"ctrl+_", "a^[y]b|c"},
	}},
	// Only the core sets End. One it never sets, at 0 or after a break, is
	// dropped, not trusted.
	{"a stale End is dropped", textedit.Lines, 10, "ab\ncd|", [][2]string{
		{"foreign ab\n}cd", "ab\n}cd"}, {"ctrl+k", "ab\n|"},
		{"foreign }ab", "}ab"}, {"ctrl+a", "|ab"},
	}},
}

func TestScripts(t *testing.T) {
	for _, s := range scripts {
		f := newField(t, s.mode, s.width, s.start)
		for i, step := range s.steps {
			if got := f.do(step[0]); got != step[1] {
				t.Errorf("%s, step %d (%q): got %q, want %q", s.name, i, step[0], got, step[1])
				break
			}
		}
	}
}

func TestUndoDepth(t *testing.T) {
	f := newField(t, textedit.Line, 0, "|")
	for range 101 {
		f.do("paste a")
	}
	for range 100 {
		f.do("ctrl+_")
	}
	if got := f.do("ctrl+_"); got != "a|" {
		t.Fatalf("after 101 undos: %q, want the oldest paste kept", got)
	}
}

// A Memory is a value: two edits from one memory share nothing writable.
func TestMemoryIsAValue(t *testing.T) {
	f := newField(t, textedit.Line, 0, "|")
	f.do("type ab")
	base := f.mem
	f.do("type c")
	g := newField(t, textedit.Line, 0, "ab|")
	g.mem = base
	g.do("type d")
	if got := f.do("ctrl+_"); got != "|" {
		t.Fatalf("fork undo: %q", got)
	}
	if got := f.do("alt+shift+z"); got != "abc|" {
		t.Fatalf("fork redo: %q", got)
	}
	h := newField(t, textedit.Line, 0, "ab|")
	h.mem = base
	if got := h.do("ctrl+_"); got != "|" {
		t.Fatalf("base undo after forks: %q", got)
	}
	if got := h.do("alt+shift+z"); got != "ab|" {
		t.Fatalf("base redo after forks: %q", got)
	}
	p := newField(t, textedit.Line, 0, "|")
	p.do("paste a")
	p.do("paste b")
	p.do("paste c")
	base = p.mem
	p.do("paste x")
	q := newField(t, textedit.Line, 0, "abc|")
	q.mem = base
	q.do("paste y")
	p.do("ctrl+_")
	if got := p.do("alt+shift+z"); got != "abcx|" {
		t.Fatalf("fork push: %q", got)
	}
	// An owner may append to a result's Insert, here trimmed to nothing.
	a := newField(t, textedit.Line, 0, "a^bc|d")
	m, r := a.mem.Key(a.mode, a.doc, a.at, nil, key(t, "c"))
	a.mem, _ = m, a.apply(r)
	_ = append(r.(textedit.Edited).Insert, textedit.Plain("x")...)
	a.do("ctrl+_")
	if got := a.do("alt+shift+z"); got != "ac|d" {
		t.Fatalf("redo after an owner appended to a result: %q", got)
	}
	// So may it to a copy's or a cut's text.
	c := newField(t, textedit.Line, 0, "a^bc|d")
	m, r = c.mem.Key(c.mode, c.doc, c.at, nil, key(t, "\x1bc"))
	c.mem, _ = m, c.apply(r)
	_ = append(r.(textedit.Copied).Text, textedit.Plain("Z")...)
	m, r = c.mem.Key(c.mode, c.doc, c.at, nil, key(t, "\x1bx"))
	c.mem, _ = m, c.apply(r)
	_ = append(r.(textedit.Cut).Text, textedit.Plain("Z")...)
	if got := c.do("ctrl+_"); got != "a^bc|d" {
		t.Fatalf("undo after an owner appended to a copy and a cut: %q", got)
	}
}

func TestFresh(t *testing.T) {
	var m textedit.Memory
	if !m.Fresh(nil) || !m.Fresh(textedit.Doc{}) || m.Fresh(textedit.Plain("x")) {
		t.Fatal("a zero memory is fresh only for an empty doc")
	}
	f := newField(t, textedit.Line, 0, "|")
	f.do("type ab")
	if !f.mem.Fresh(textedit.Plain("ab")) {
		t.Fatal("an equal doc is not fresh")
	}
	if f.mem.Fresh(textedit.Plain("abc")) {
		t.Fatal("a changed doc is fresh")
	}
	f.do("backspace")
	f.do("backspace")
	if !f.mem.Fresh(nil) || f.mem.Fresh(textedit.Plain("x")) {
		t.Fatal("an emptied doc: fresh is wrong")
	}
	g := newField(t, textedit.Line, 0, "a|bc")
	g.do("type x")
	for doc, fresh := range map[string]bool{"axbc": true, "aybc": false, "abxc": false, "zxbc": false, "axbz": false, "axb": false, "axbcd": false} {
		if g.mem.Fresh(textedit.Plain(doc)) != fresh {
			t.Errorf("after typing x into abc, Fresh(%q) is %v", doc, !fresh)
		}
	}
}

func TestSegments(t *testing.T) {
	pr := &api.PullRequestContext{Number: 7, URL: "u"}
	comment := &api.ReviewComment{ID: "c", Path: "p"}
	segments := []api.ReviewSegment{
		{Text: new("é\r\n")}, {Text: new("👩‍👩‍👧")}, {Citation: &api.ReviewCitation{ID: "x", Text: "one"}},
		{}, {Text: new("")}, {PullRequest: pr}, {ReviewComment: comment}, {Text: new("z")},
	}
	d := textedit.FromSegments(segments)
	if len(d) != 7 {
		t.Fatalf("size %d, want 7", len(d))
	}
	want := []api.ReviewSegment{
		{Text: new("é\r\n👩‍👩‍👧")}, {Citation: &api.ReviewCitation{ID: "x", Text: "one"}},
		{PullRequest: pr}, {ReviewComment: comment}, {Text: new("z")},
	}
	if got := d.Segments(); !reflect.DeepEqual(got, want) {
		t.Fatalf("segments %#v", got)
	}
	if got := textedit.Doc(nil).Segments(); got == nil || len(got) != 0 {
		t.Fatalf("empty segments %#v", got)
	}
	label := func(s api.ReviewSegment) string {
		if s.Citation != nil {
			return "<" + s.Citation.Text + ">"
		}
		return "#"
	}
	if got := d.String(label); got != "é\r\n👩‍👩‍👧<one>##z" {
		t.Fatalf("string %q", got)
	}
	other := textedit.FromSegments([]api.ReviewSegment{
		{Text: new("é\r\n👩‍👩‍👧")}, {Citation: &api.ReviewCitation{ID: "x", Text: "renamed"}},
		{PullRequest: &api.PullRequestContext{Number: 7, URL: "u"}}, {ReviewComment: &api.ReviewComment{ID: "c", Path: "p"}},
		{Text: new("z")},
	})
	if !textedit.Same(d, other) {
		t.Fatal("chips equal as the composer compares them are not the same")
	}
	for _, changed := range [][]api.ReviewSegment{
		{{Text: new("é\r\n👩‍👩‍👧")}, {Citation: &api.ReviewCitation{ID: "y"}}, {PullRequest: pr}, {ReviewComment: comment}, {Text: new("z")}},
		{{Text: new("é\r\n👩‍👩‍👧")}, {Citation: &api.ReviewCitation{ID: "x"}}, {PullRequest: &api.PullRequestContext{Number: 8}}, {ReviewComment: comment}, {Text: new("z")}},
		{{Text: new("é\r\n👩‍👩‍👧")}, {Citation: &api.ReviewCitation{ID: "x"}}, {PullRequest: pr}, {ReviewComment: &api.ReviewComment{ID: "d", Path: "p"}}, {Text: new("z")}},
		{{Text: new("é\r\n👩‍👩‍👧")}, {Text: new("x")}, {PullRequest: pr}, {ReviewComment: comment}, {Text: new("z")}},
		{{Text: new("é\r\n👩‍👩‍👧")}, {Citation: &api.ReviewCitation{ID: "x"}}, {PullRequest: pr}, {ReviewComment: comment}},
	} {
		if textedit.Same(d, textedit.FromSegments(changed)) {
			t.Fatalf("%v is the same", changed)
		}
	}
	a, _ := d[3].Segment()
	if _, text := d[3].Text(); text || a.Citation.ID != "x" {
		t.Fatal("a chip atom")
	}
	if g, text := d[0].Text(); !text || g != "é" {
		t.Fatal("a grapheme atom")
	}
}

// field is a minimal owner: it applies every result and keeps every memory.
type field struct {
	t     *testing.T
	mode  textedit.Mode
	width int
	doc   textedit.Doc
	at    textedit.Cursor
	mem   textedit.Memory
}

func newField(t *testing.T, mode textedit.Mode, width int, start string) *field {
	f := &field{t: t, mode: mode, width: width}
	f.doc, f.at = state(start)
	// A field's first operation seeds its memory. A copy with nothing
	// selected does only that, so a starting selection survives the guard.
	f.mem, _ = f.mem.Key(mode, f.doc, textedit.Cursor{}, f.layout("alt+c"), key(t, "\x1bc"))
	return f
}

// layout is op's Key argument: nil in a line, which must never ask for one.
// In lines only row motion, row kills and vertical motion may build it, so
// typing never pays for a layout.
func (f *field) layout(op string) func() textedit.Layout {
	if f.mode == textedit.Line {
		return nil
	}
	return func() textedit.Layout {
		if !slices.Contains(strings.Fields("ctrl+a ctrl+e home end up down ctrl+u ctrl+k"), strings.ToLower(strings.Replace(op, "shift+", "", 1))) {
			f.t.Errorf("%q builds a layout", op)
		}
		return wrap(f.doc, f.width)
	}
}

func (f *field) do(op string) string {
	verb, arg, _ := strings.Cut(op, " ")
	var r textedit.Result
	switch verb {
	case "type":
		note := ""
		for _, a := range textedit.Plain(arg) {
			g, _ := a.Text()
			f.mem, r = f.mem.Key(f.mode, f.doc, f.at, f.layout(verb), key(f.t, g))
			note += f.apply(r)
		}
		return f.state() + note
	case "paste":
		text, _ := state(arg)
		f.mem, r = f.mem.Insert(f.mode, f.doc, f.at, text)
	case "foreign":
		f.doc, f.at = state(arg)
		return f.state()
	case "press", "drag":
		var row, col int
		fmt.Sscanf(arg, "%d,%d", &row, &col)
		f.mem, r = f.mem.Press(f.doc, f.at, wrap(f.doc, f.width), textedit.Cell{Row: row, Col: col}, verb == "drag")
	case "clear":
		f.mem, r = f.mem.Clear(f.doc)
	default:
		f.mem, r = f.mem.Key(f.mode, f.doc, f.at, f.layout(op), key(f.t, chord(f.t, op)))
	}
	note := f.apply(r)
	return f.state() + note
}

// apply applies r as an owner does. It notes what the owner would see besides
// the doc and the cursor, and any broken postcondition.
func (f *field) apply(r textedit.Result) string {
	note := ""
	switch r := r.(type) {
	case textedit.Ignored:
		return " ignored"
	case textedit.Copied:
		return " clip:" + r.Text.String(label)
	case textedit.Edge:
		return map[bool]string{false: " edge:up", true: " edge:down"}[r.Down]
	case textedit.Moved:
		f.at = r.To
	case textedit.Edited:
		note = f.edit(r)
	case textedit.Cut:
		note = f.edit(r.Edited) + " clip:" + r.Text.String(label)
	default:
		f.t.Fatalf("result %#v", r)
	}
	if f.at.Caret < 0 || f.at.Caret > len(f.doc) || f.at.Anchor < 0 || f.at.Anchor > len(f.doc) {
		return note + " out of bounds"
	}
	// The composer reads its doc back from joined segments: that doc must be
	// this one, and this view's own result must leave the memory fresh for it.
	if owner := textedit.FromSegments(f.doc.Segments()); !textedit.Same(owner, f.doc) || !f.mem.Fresh(owner) {
		note += " stale"
	}
	return note
}

// edit applies e, and notes an atom e replaces with an equal one: every edit
// is a minimal splice.
func (f *field) edit(e textedit.Edited) string {
	note := ""
	if n := len(e.Insert); e.Start < e.End && n > 0 &&
		(textedit.Same(f.doc[e.Start:e.Start+1], e.Insert[:1]) || textedit.Same(f.doc[e.End-1:e.End], e.Insert[n-1:])) {
		note = fmt.Sprintf(" unminimal %d:%d", e.Start, e.End)
	}
	f.doc, f.at = f.doc.Replace(e.Start, e.End, e.Insert), e.To
	return note
}

func (f *field) state() string {
	var b strings.Builder
	for i := 0; i <= len(f.doc); i++ {
		if i == f.at.Anchor && f.at.Anchor != f.at.Caret {
			b.WriteString("^")
		}
		if i == f.at.Caret {
			b.WriteString(map[bool]string{false: "|", true: "}"}[f.at.End])
		}
		if i < len(f.doc) {
			b.WriteString(f.doc[i : i+1].String(label))
		}
	}
	return b.String()
}

func label(s api.ReviewSegment) string { return "[" + s.Citation.ID + "]" }

// state reads a field from text: | is the caret, } the caret at a soft
// row's end, ^ the anchor, and [x] a citation chip.
func state(s string) (textedit.Doc, textedit.Cursor) {
	var d textedit.Doc
	at := textedit.Cursor{Anchor: -1}
	text := ""
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '|', '}', '^', '[':
			d, text = append(d, textedit.Plain(text)...), ""
		}
		switch s[i] {
		case '|', '}':
			at.Caret, at.End = len(d), s[i] == '}'
		case '^':
			at.Anchor = len(d)
		case '[':
			j := strings.IndexByte(s[i:], ']')
			d = append(d, textedit.FromSegments([]api.ReviewSegment{{Citation: &api.ReviewCitation{ID: s[i+1 : i+j]}}})...)
			i += j
		default:
			text += s[i : i+1]
		}
	}
	d = append(d, textedit.Plain(text)...)
	if at.Anchor < 0 {
		at.Anchor = at.Caret
	}
	return d, at
}

// wrap lays d out as the composer does, in rows of width columns (0: one
// row), a chip three columns wide, though it wraps graphemes, not words. A
// position at a soft wrap takes the lower row's first cell. A full row has no
// cell at its end, so a break or the end after it starts a row of its own,
// and a space after it paints nothing in the next row's first cell.
func wrap(d textedit.Doc, width int) textedit.Layout {
	l := make(textedit.Layout, len(d)+1)
	row, col := 0, 0
	for i := range l {
		g, w := "", 1 // a break and the end need one free column
		if i < len(d) {
			if s, text := d[i].Text(); text {
				g = s
			} else {
				w = 3
			}
		}
		if width > 0 && col > 0 && col+w > width {
			row, col = row+1, 0
			if g == " " {
				w = 0
			}
		}
		l[i] = textedit.Cell{Row: row, Col: col}
		col += w
		if g == "\n" || g == "\r\n" {
			row, col = row+1, 0
		}
	}
	return l
}

// key decodes bytes as skid's reader does.
func key(t *testing.T, b string) tea.Key {
	t.Helper()
	var decoder uv.EventDecoder
	n, ev := decoder.Decode([]byte(b))
	k, ok := ev.(uv.KeyPressEvent)
	if !ok || n != len(b) {
		t.Fatalf("%q decodes to %#v after %d of %d bytes", b, ev, n, len(b))
	}
	return tea.Key(k)
}

// chord returns the bytes of a spelling the keymap lists.
func chord(t *testing.T, spelled string) string {
	t.Helper()
	for _, row := range keymap {
		for _, s := range row.keys {
			if s.spelled == spelled {
				return s.bytes
			}
		}
	}
	t.Fatalf("no bytes for %q", spelled)
	return ""
}
