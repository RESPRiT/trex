package render

import (
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

func TestTitleText(t *testing.T) {
	long := strings.Repeat("a", MaxTitle)
	for _, tc := range []struct {
		name, in, want string
	}{
		{"plain", "vim main.go", "vim main.go"},
		{"empty", "", ""},
		{"wide and emoji", "日本 🙂 e\u0301", "日本 🙂 e\u0301"},
		{"BEL", "a\ab", "ab"},
		{"ESC", "a\x1bb", "ab"},
		{"ST as ESC backslash", "a\x1b\\b", "a\\b"},
		{"ST as C1", "a\u009cb", "ab"},
		{"ST as a raw 8-bit byte", "a\x9cb", "ab"},
		{"an OSC inside", "x\x1b]0;evil\x07y", "x]0;evily"},
		{"C0", "a\x00\t\n\r\x1fb", "ab"},
		{"DEL", "a\x7fb", "ab"},
		{"C1", "a\u0080\u0085\u009b\u009fb", "ab"},
		{"invalid UTF-8", "a\xffb\xc3", "ab"},
		{"a real U+FFFD stays", "a\ufffdb", "a\ufffdb"},
		{"bidi override", "abc\u202eexe.txt", "abcexe.txt"},
		{"bidi isolates and marks", "\u2066a\u2069\u200e\u200f\u061cb\u202a\u202c", "ab"},
		{"separators", "a\u2028b\u2029c", "abc"},
		{"joiners and variation selectors kept", "a\u200cb\u200dc\ufe0f d\u180b e\U000E0100", "a\u200cb\u200dc\ufe0f d\u180b e\U000E0100"},
		{"a run of joiners and selectors", "a" + strings.Repeat("\u200d\u200c\ufe0f", 90), "a\u200d"},
		{"a selector and a joiner", "a" + strings.Repeat("\ufe0f\u200d", 90), "a\ufe0f\u200d"},
		{"a selector after a joiner", "a\u200d\ufe0f", "a\u200d"},
		{"two selectors", "a\ufe0f\ufe0e", "a\ufe0f"},
		{"a leading joiner", "\u200d\ufe0fa", "a"},
		{"a joiner after a dropped character", "a\u202e\u200d", "a\u200d"},
		{"emoji ZWJ sequence", "\U0001F468\u200d\U0001F469\u200d\U0001F467", "\U0001F468\u200d\U0001F469\u200d\U0001F467"},
		{"emoji, selector, joiner, emoji", "\u2764\ufe0f\u200d\U0001F525", "\u2764\ufe0f\u200d\U0001F525"},
		{"keycap", "1\ufe0f\u20e3#\ufe0f\u20e3", "1\ufe0f\u20e3#\ufe0f\u20e3"},
		{"Mongolian free variation selector", "\u1820\u180b\u1821", "\u1820\u180b\u1821"},
		{"Persian non-joiner", "\u0645\u06cc\u200c\u062e\u0648\u0627\u0647\u0645", "\u0645\u06cc\u200c\u062e\u0648\u0627\u0647\u0645"},
		{"joiners dropped with what they followed", "\u200b\u200d\x1b\u200c", ""},
		{"zero-width space dropped", "a\u200bb", "ab"},
		{"visible format characters kept", "\u0600\u06dd\U00013430", "\u0600\u06dd\U00013430"},
		{"emoji tag sequence kept", flagScotland, flagScotland},
		{"tags after a dropped character", "\U0001F3F4\u200b\U000E0067\U000E0062\U000E007F", "\U0001F3F4"},
		{"six tags", "\U0001F3F4\U000E0061\U000E0062\U000E0063\U000E0064\U000E0065\U000E0066\U000E007F", "\U0001F3F4\U000E0061\U000E0062\U000E0063\U000E0064\U000E0065\U000E0066\U000E007F"},
		{"digits", "\U0001F3F4\U000E0075\U000E0073\U000E0030\U000E0036\U000E007F", "\U0001F3F4\U000E0075\U000E0073\U000E0030\U000E0036\U000E007F"},
		{"seven tags", "\U0001F3F4\U000E0061\U000E0062\U000E0063\U000E0064\U000E0065\U000E0066\U000E0067\U000E007F", "\U0001F3F4"},
		{"no tags, just the cancel tag", "\U0001F3F4\U000E007F", "\U0001F3F4"},
		{"a capital tag", "\U0001F3F4\U000E0047\U000E0042\U000E007F", "\U0001F3F4"},
		{"a tag space", "\U0001F3F4\U000E0067\U000E0020\U000E007F", "\U0001F3F4"},
		{"no cancel tag", "\U0001F3F4\U000E0067\U000E0062x", "\U0001F3F4x"},
		{"a joiner after the tags", flagScotland + "\u200d\U0001F308", flagScotland + "\U0001F308"},
		{"tags outside a sequence", "a\U000E0067b\U000E007Fc", "abc"},
		{"tags after the cancel tag", flagScotland + "\U000E0067", flagScotland},
		{"tags after other text", "\U0001F3F4x\U000E0067", "\U0001F3F4x"},
		{"tag sequence cut whole", long[:MaxTitle-10] + flagScotland, long[:MaxTitle-10]},
		{"a long run of tags", "\U0001F3F4" + strings.Repeat("\U000E0067", 100) + "\U000E007F", "\U0001F3F4"},
		{"exactly MaxTitle", long, long},
		{"cut at MaxTitle", long + "b", long},
		{"cut before a wide character", long[:MaxTitle-2] + "日", long[:MaxTitle-2]},
		{"cut before a cluster", long[:MaxTitle-1] + "e\u0301", long[:MaxTitle-1]},
		{"controls dropped before the cut", "\x1b\x1b" + long + "b", long},
		{"one cluster longer than MaxTitle", "e" + strings.Repeat("\u0301", MaxTitle), "e" + strings.Repeat("\u0301", (MaxTitle-1)/2)},
	} {
		got := TitleText(tc.in)
		if got != tc.want {
			t.Errorf("%s: TitleText(%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
		if again := TitleText(got); again != got {
			t.Errorf("%s: not idempotent: %q then %q", tc.name, got, again)
		}
	}
}

// flagScotland is an emoji tag sequence.
const flagScotland = "\U0001F3F4\U000E0067\U000E0062\U000E0073\U000E0063\U000E0074\U000E007F"

// Every Default_Ignorable_Code_Point but the joiners and variation
// selectors is dropped, and so are the interlinear annotation
// characters; the tags are tested in TestTitleText.
func TestTitleTextIgnorables(t *testing.T) {
	ranges := [][2]rune{
		{0x00ad, 0x00ad}, {0x034f, 0x034f}, {0x061c, 0x061c}, {0x115f, 0x1160}, {0x17b4, 0x17b5},
		{0x180e, 0x180e}, {0x200b, 0x200b}, {0x200e, 0x200f}, {0x202a, 0x202e}, {0x2060, 0x206f},
		{0x3164, 0x3164}, {0xfeff, 0xfeff}, {0xffa0, 0xffa0}, {0xfff0, 0xfffb}, {0x1bca0, 0x1bca3},
		{0x1d173, 0x1d17a}, {0xe0000, 0xe001f}, {0xe0080, 0xe00ff}, {0xe01f0, 0xe0fff},
	}
	for _, rg := range ranges {
		for r := rg[0]; r <= rg[1]; r++ {
			if got := TitleText("a" + string(r) + "b"); got != "ab" {
				t.Errorf("%U kept: %q", r, got)
			}
		}
	}
}

// TitleText reads only what it keeps, so a huge title costs no more than
// a short one.
func TestTitleTextLong(t *testing.T) {
	s := strings.Repeat("\x1bé", 1<<20)
	if got := TitleText(s); got != strings.Repeat("é", MaxTitle/2) {
		t.Errorf("got %d bytes", len(got))
	}
	if n := testing.AllocsPerRun(10, func() { TitleText(s) }); n > 3 {
		t.Errorf("%v allocations", n)
	}
}

func TestTitle(t *testing.T) {
	if got := string(Title("a\x1b]2;b\ac")); got != "\x1b]2;a]2;bc\a" {
		t.Errorf("Title = %q", got)
	}
	if got := string(Title("")); got != "\x1b]2;\a" {
		t.Errorf("empty Title = %q", got)
	}
}

func FuzzTitleText(f *testing.F) {
	for _, s := range []string{"", "vim", "a\x1b\\b", "\u009c", "\xff\xfe", "\u202eabc", strings.Repeat("日", 100), "e" + strings.Repeat("\u0301", 300), flagScotland, "a" + flagScotland[4:] + "x", "a" + strings.Repeat("\u200d\u200c\ufe0f", 90), "\u2764\ufe0f\u200d\U0001F525", strings.Repeat("a", 250) + flagScotland} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		got := TitleText(s)
		if !utf8.ValidString(got) {
			t.Fatalf("invalid UTF-8: %q", got)
		}
		if len(got) > MaxTitle {
			t.Fatalf("%d bytes", len(got))
		}
		for i := 0; i < len(got); i++ {
			if got[i] < 0x20 || got[i] == 0x7f {
				t.Fatalf("byte %#x at %d in %q", got[i], i, got)
			}
		}
		// Tags only as a subdivision flag's.
		for i := 0; i < len(got); {
			r, n := utf8.DecodeRuneInString(got[i:])
			i += n
			if r == blackFlag {
				i += flagTags(got[i:])
			} else if isTag(r) {
				t.Fatalf("tag %U outside a subdivision flag in %q", r, got)
			}
		}
		for _, r := range got {
			switch {
			case r >= 0x80 && r <= 0x9f:
				t.Fatalf("C1 %U in %q", r, got)
			case unicode.Is(unicode.Bidi_Control, r), r == 0x2028, r == 0x2029, r >= 0xfff9 && r <= 0xfffb:
				t.Fatalf("%U in %q", r, got)
			case isTag(r):
			case !titleRune(r):
				t.Fatalf("dropped %U in %q", r, got)
			}
		}
		// Joiners and selectors: at most a selector and then a joiner,
		// and only after something visible.
		run, prev := 0, rune(-1)
		for _, r := range got {
			if r == 0x200c || r == 0x200d || unicode.Is(unicode.Variation_Selector, r) {
				if run++; run > 2 || prev < 0 || run == 2 && (r != 0x200c && r != 0x200d || prev == 0x200c || prev == 0x200d) {
					t.Fatalf("joiners and selectors %q in %q", string(r), got)
				}
			} else {
				run = 0
			}
			prev = r
		}
		if again := TitleText(got); again != got {
			t.Fatalf("not idempotent: %q then %q", got, again)
		}
	})
}
