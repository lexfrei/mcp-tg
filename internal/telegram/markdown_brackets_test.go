package telegram

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/gotd/td/tg"
)

// describeEntities renders each entity as kind[covered text]target, in
// order of appearance in the text.
func describeEntities(t *testing.T, plain string, entities []tg.MessageEntityClass) []string {
	t.Helper()

	units := len(utf16.Encode([]rune(plain)))
	out := make([]string, 0, len(entities))

	sorted := slices.Clone(entities)
	slices.SortStableFunc(sorted, func(a, b tg.MessageEntityClass) int { return a.GetOffset() - b.GetOffset() })

	for _, ent := range sorted {
		if ent.GetOffset() < 0 || ent.GetLength() <= 0 || ent.GetOffset()+ent.GetLength() > units {
			t.Fatalf("entity %+v lies outside %q", ent, plain)
		}

		covered := preSlice(plain, ent.GetOffset(), ent.GetLength())

		switch typed := ent.(type) {
		case *tg.MessageEntityTextURL:
			out = append(out, fmt.Sprintf("url[%s]%s", covered, typed.URL))
		case *tg.MessageEntityCustomEmoji:
			out = append(out, fmt.Sprintf("emoji[%s]%d", covered, typed.DocumentID))
		case *tg.MessageEntityCode:
			out = append(out, fmt.Sprintf("code[%s]", covered))
		case *tg.MessageEntityBold:
			out = append(out, fmt.Sprintf("bold[%s]", covered))
		case *tg.MessageEntityItalic:
			out = append(out, fmt.Sprintf("italic[%s]", covered))
		case *tg.MessageEntityBlockquote:
			out = append(out, fmt.Sprintf("quote[%s]", covered))
		case *tg.MessageEntityPre:
			out = append(out, fmt.Sprintf("pre[%s]", covered))
		case *tg.MessageEntityUnderline:
			out = append(out, fmt.Sprintf("underline[%s]", covered))
		case *tg.MessageEntityStrike:
			out = append(out, fmt.Sprintf("strike[%s]", covered))
		case *tg.MessageEntitySpoiler:
			out = append(out, fmt.Sprintf("spoiler[%s]", covered))
		default:
			out = append(out, fmt.Sprintf("%T[%s]", ent, covered))
		}
	}

	return out
}

func TestParseMarkdown_BracketsPairWithTheirOwnTarget(t *testing.T) {
	const docs = "url[docs]https://example.com"

	emoji := emojiMarkup(robot, "5")

	cases := []struct {
		name, input, plain string
		want               []string
	}{
		{"tag before a link", "[INFO] see [docs](https://example.com)", "[INFO] see docs", []string{docs}},
		{"tag before an emoji", "[INFO] deployed " + emoji + " ok", "[INFO] deployed " + robot + " ok", []string{"emoji[" + robot + "]5"}},
		{"task list item", "- [ ] todo " + emoji, "- [ ] todo " + robot, []string{"emoji[" + robot + "]5"}},
		{"unclosed bracket", "a [b and [docs](https://example.com)", "a [b and docs", []string{docs}},
		{"footnote after a bang", "wow![1] and " + emoji, "wow![1] and " + robot, []string{"emoji[" + robot + "]5"}},
		{
			"footnote, line breaks and other markup", "wow![1] and\n\n**b** `c` " + emoji, "wow![1] and\n\nb c " + robot,
			[]string{"bold[b]", "code[c]", "emoji[" + robot + "]5"},
		},
		{"emoji spelling in code", "use ![alt] as `" + emoji + "`", "use ![alt] as " + emoji, []string{"code[" + emoji + "]"}},
		{"link spelling in code", "[a `](b)` c", "[a ](b) c", []string{"code[](b)]"}},
		{"code inside the link text", "[a `]` b](https://example.com)", "a ] b", []string{"url[a ] b]https://example.com"}},
		{"unpaired backtick inside the link text", "[it`s](https://example.com)", "it`s", []string{"url[it`s]https://example.com"}},
		{"nested brackets stay in the link text", "[[1]](https://example.com)", "[1]", []string{"url[[1]]https://example.com"}},
		{"escaped closing bracket", `[a\]b](https://example.com)`, "a]b", []string{"url[a]b]https://example.com"}},
		{"escaped opening bracket", `\[INFO] see [docs](https://example.com)`, "[INFO] see docs", []string{docs}},
		{"escaped bracket inside the link text", `[a\[b](https://example.com)`, "a[b", []string{"url[a[b]https://example.com"}},
		{"space before the target", "[a] (b) [docs](https://example.com)", "[a] (b) docs", []string{docs}},
		{"link inside a link", "[a [docs](https://example.com) b](https://example.org)", "[a docs b](https://example.org)", []string{docs}},
		{"unclosed target", "[a](b [c", "[a](b [c", nil},
		{"bracket at the end", "[a]", "[a]", nil},
		{
			"closing bracket inside an autolink", "[see <https://example.com/?q=](x)>", "[see https://example.com/?q=](x)",
			[]string{"url[https://example.com/?q=](x)]https://example.com/?q=](x)"},
		},
		{
			"no autolink from an earlier bracket", "a <b and <https://example.com>", "a <b and https://example.com",
			[]string{"url[https://example.com]https://example.com"},
		},
		{
			"no autolink across another bracket", "a<b<https://example.com>", "a<bhttps://example.com",
			[]string{"url[https://example.com]https://example.com"},
		},
		{"no autolink across a space", "a <b https://example.com>", "a <b https://example.com>", nil},
		{"link over several lines", "[a\nb](https://example.com)", "a\nb", []string{"url[a\nb]https://example.com"}},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			plain, entities := ParseMarkdown(test.input)
			if plain != test.plain {
				t.Errorf("plain = %q, want %q", plain, test.plain)
			}

			if got := describeEntities(t, plain, entities); !slices.Equal(got, test.want) {
				t.Errorf("entities = %q, want %q", got, test.want)
			}

			err := ValidateMarkdown(test.input)
			if err != nil {
				t.Errorf("ValidateMarkdown = %v, want nil", err)
			}
		})
	}
}

func TestParseMarkdown_LinkTargetWithParentheses(t *testing.T) {
	cases := []struct{ name, target, url, rest string }{
		{"balanced", "https://example.com/x_(y)", "https://example.com/x_(y)", ""},
		{"nested", "https://example.com/((a)(b))c", "https://example.com/((a)(b))c", ""},
		{"escaped pair", `https://example.com/\(y\)`, "https://example.com/(y)", ""},
		{"escaped closing one", `https://example.com/y\)`, "https://example.com/y)", ""},
		{"escaped opening one", `https://example.com/\(y`, "https://example.com/(y", ""},
		{"other escapes", `https://example.com/a\_b\\c`, `https://example.com/a_b\c`, ""},
		{"backslash that escapes nothing", `https://example.com/a\b`, `https://example.com/a\b`, ""},
		{"unbalanced beyond any sane nesting", strings.Repeat("(", 40) + "a", strings.Repeat("(", 40) + "a", ""},
		{"unbalanced", "https://example.com/x_(y", "https://example.com/x_(y", ""},
		{"unbalanced, with a parenthesis later on", "https://example.com/x_(y", "https://example.com/x_(y", " (see) :)"},
		{"unbalanced, before a line break", "https://example.com/x_(y", "https://example.com/x_(y", "\n:)"},
		{"nothing after it is eaten", "https://example.com", "https://example.com", " (see)"},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			plain, entities := ParseMarkdown("[a](" + test.target + ")" + test.rest)
			if plain != "a"+test.rest {
				t.Errorf("plain = %q, want %q", plain, "a"+test.rest)
			}

			if got := describeEntities(t, plain, entities); !slices.Equal(got, []string{"url[a]" + test.url}) {
				t.Errorf("entities = %q, want a link to %q", got, test.url)
			}
		})
	}
}

func TestParseMarkdown_MarkupInsideALinkText(t *testing.T) {
	cases := []struct {
		text, plain string
		inner       []string
	}{
		{"**b**", "b", []string{"bold[b]"}},
		{"*i*", "i", []string{"italic[i]"}},
		{"__u__", "u", []string{"underline[u]"}},
		{"~~s~~", "s", []string{"strike[s]"}},
		{"||p||", "p", []string{"spoiler[p]"}},
		{"the **new " + robot + "** docs", "the new " + robot + " docs", []string{"bold[new " + robot + "]"}},
		{"**a *b* c**", "a b c", []string{"bold[a b c]", "italic[b]"}},
		{`a \*b\* **c**`, "a *b* c", []string{"bold[c]"}},
		// Telegram combines neither code nor another link with a link.
		{"`code`", "code", nil},
		{"`a\\*b` **c**", "a\\*b c", []string{"bold[c]"}},
		{"**`code`**", "code", []string{"bold[code]"}},
		{"see <https://example.org/a\\_b>", "see https://example.org/a\\_b", nil},
		{"snake_case_name", "snake_case_name", nil},
		{"[1] **b**", "[1] b", []string{"bold[b]"}},
		{"2 * 3 * 4", "2 * 3 * 4", nil},
		{"*.go and *.md", "*.go and *.md", nil},
		{"a || b || c", "a || b || c", nil},
		{"2 ** 3 ** 4", "2 ** 3 ** 4", nil},
		{"*\u00a0a*", "*\u00a0a*", nil},
		{"*a * b*", "a * b", []string{"italic[a * b]"}},
		{"**a * b * c**", "a * b * c", []string{"bold[a * b * c]"}},
		{"*a **b*", "a **b", []string{"italic[a **b]"}},
		{"` a `", " a ", nil},
	}

	for _, test := range cases {
		t.Run(test.text, func(t *testing.T) {
			plain, entities := ParseMarkdown(robot + " [" + test.text + "](https://example.com) **after**")
			if want := robot + " " + test.plain + " after"; plain != want {
				t.Fatalf("plain = %q, want %q", plain, want)
			}

			want := slices.Concat([]string{"url[" + test.plain + "]https://example.com"}, test.inner, []string{"bold[after]"})
			if got := describeEntities(t, plain, entities); !slices.Equal(got, want) {
				t.Errorf("entities = %q, want %q", got, want)
			}
		})
	}
}

// Emphasis does not respect code spans, so it can expose a link or an
// emoji that the bracket search skipped as code.
func TestParseMarkdown_EmphasisExposingALinkInsideALink(t *testing.T) {
	plain, entities := ParseMarkdown("[**`**[x](https://example.org)`](https://example.com)")
	if plain != "`x`" {
		t.Errorf("plain = %q, want %q", plain, "`x`")
	}

	if got, want := describeEntities(t, plain, entities), []string{"url[`x`]https://example.com", "bold[`]"}; !slices.Equal(got, want) {
		t.Errorf("entities = %q, want %q", got, want)
	}

	err := ValidateMarkdown("[**`**" + emojiMarkup(robot, "5") + "`](https://example.com)")
	if !errors.Is(err, ErrCustomEmojiInLink) {
		t.Errorf("ValidateMarkdown = %v, want ErrCustomEmojiInLink", err)
	}
}

// Without a balance the target ends at its first ")", escaped or not.
func TestParseMarkdown_EscapedParenthesisDoesNotReachIntoProse(t *testing.T) {
	cases := []struct {
		input, plain string
		want         []string
	}{
		{`[a](b\)`, "a", []string{`url[a]b\`}},
		{`[a](C:\d\) and (c)`, "a and (c)", []string{`url[a]C:\d\`}},
		{`[a](C:\d\),[b](https://example.com)`, "a,b", []string{`url[a]C:\d\`, "url[b]https://example.com"}},
		{`[a](https://example.com/\),(see)`, "a,(see)", []string{`url[a]https://example.com/\`}},
	}

	for _, test := range cases {
		plain, entities := ParseMarkdown(test.input)
		if plain != test.plain {
			t.Errorf("%q: plain = %q, want %q", test.input, plain, test.plain)
		}

		if got := describeEntities(t, plain, entities); !slices.Equal(got, test.want) {
			t.Errorf("%q: entities = %q, want %q", test.input, got, test.want)
		}
	}
}

func TestCustomEmojiInsideALinkWithParenthesesIsRefused(t *testing.T) {
	err := ValidateMarkdown("[" + emojiMarkup(robot, "5") + "](https://example.com/x_(y))")
	if !errors.Is(err, ErrCustomEmojiInLink) {
		t.Errorf("ValidateMarkdown = %v, want ErrCustomEmojiInLink", err)
	}
}

func TestValidateMarkdown_IgnoresABadEmojiSpellingInCode(t *testing.T) {
	err := ValidateMarkdown("use ![alt] as `![x](tg://emoji?id=N)` ok")
	if err != nil {
		t.Errorf("ValidateMarkdown = %v, want nil", err)
	}
}

// ParseMarkdown cannot fail, so on that path the emoji survives and the
// link does not.
func TestCustomEmojiInsideALinkIsRefused(t *testing.T) {
	emoji := emojiMarkup(robot, "5")

	for _, input := range []string{
		"[" + emoji + "](https://example.com)",
		"[hi " + emoji + " there](https://example.com)",
		"[**hi " + emoji + "**](https://example.com)",
		"**[hi " + emoji + "](https://example.com)**",
		"[[1] " + emoji + "](https://example.com)",
		"[a [b " + emoji + "](https://example.org) c](https://example.com)",
		"[" + emojiMarkup(robot, "x") + "](https://example.com)",
		"![" + emoji + "](https://example.com/a.png)",
		"![a " + emoji + "](tg://emoji?id=6)",
		"[" + emojiMarkup(robot, "]") + " a](https://example.com)",
	} {
		err := ValidateMarkdown(input)
		if !errors.Is(err, ErrCustomEmojiInLink) {
			t.Errorf("ValidateMarkdown(%q) = %v, want ErrCustomEmojiInLink", input, err)
		}
	}

	plain, entities := ParseMarkdown("[" + emoji + "](https://example.com)")
	if want := "[" + robot + "](https://example.com)"; plain != want {
		t.Errorf("plain = %q, want %q", plain, want)
	}

	if got := describeEntities(t, plain, entities); !slices.Equal(got, []string{"emoji[" + robot + "]5"}) {
		t.Errorf("entities = %q, want the emoji alone", got)
	}
}

func TestCustomEmojiNextToALinkIsAccepted(t *testing.T) {
	emoji := emojiMarkup(robot, "5")

	for _, input := range []string{
		emoji + "[docs](https://example.com)",
		"[docs](https://example.com)" + emoji,
		"[INFO " + emoji + " [docs](https://example.com)",
		"[INFO " + emoji + "] [docs](https://example.com)",
		"[`" + emoji + "`](https://example.com)",
	} {
		err := ValidateMarkdown(input)
		if err != nil {
			t.Errorf("ValidateMarkdown(%q) = %v, want nil", input, err)
		}
	}
}

// Random text built from pieces whose rendering is known one by one: the
// result must be the concatenation, and every entity must cover exactly
// the text it was written over. Brackets that open nothing are mixed in
// on purpose, and so is every rune width.
func TestParseMarkdown_RandomTextKeepsEveryEntityOnItsText(t *testing.T) {
	type piece struct {
		source, plain string
		entity        string
	}

	family := "\U0001F469\u200D\U0001F469\u200D\U0001F467"
	flag := "\U0001F1E8\U0001F1FF"
	keycap := "1\uFE0F\u20E3"

	pieces := []piece{
		{"[INFO] ", "[INFO] ", ""},
		{"[ ] ", "[ ] ", ""},
		{"![1] ", "![1] ", ""},
		{"[", "[", ""},
		{"![", "![", ""},
		{"] ", "] ", ""},
		{`\[`, "[", ""},
		{`\]`, "]", ""},
		{`\*`, "*", ""},
		{`\` + robot, robot, ""},
		{"\n", "\n", ""},
		{"e\u0301", "e\u0301", ""},
		{family, family, ""},
		{"(x) ", "(x) ", ""},
		{"`a](b)`", "a](b)", "code[a](b)]"},
		{"`c\\d" + robot + "[`", "c\\d" + robot + "[", "code[c\\d" + robot + "[]"},
		{"[docs](https://example.com)", "docs", "url[docs]https://example.com"},
		{"[x](https://example.com/a_(b)_(c))", "x", "url[x]https://example.com/a_(b)_(c)"},
		{`[x](https://example.com/\)\_)`, "x", "url[x]https://example.com/)_"},
		{"[x](https://example.com/(a) ", "x ", "url[x]https://example.com/(a"},
		{"[[1] " + family + "](https://example.com)", "[1] " + family, "url[[1] " + family + "]https://example.com"},
		{"[`]`" + robot + `\]` + "](https://example.com)", "]" + robot + "]", "url[]" + robot + "]]https://example.com"},
		{"[**" + family + "**](https://example.com/x_(y))", family, "url[" + family + "]https://example.com/x_(y)|bold[" + family + "]"},
		{
			`[\*` + robot + "**b `c\\*` ||d||** e](https://example.com)", "*" + robot + "b c\\* d e",
			"url[*" + robot + "b c\\* d e]https://example.com|bold[b c\\* d]|spoiler[d]",
		},
		{
			"[2 * 3 * 4 ~~ **c ** d** __ e](https://example.com)", "2 * 3 * 4 ~~ c ** d __ e",
			"url[2 * 3 * 4 ~~ c ** d __ e]https://example.com|bold[c ** d]",
		},
		{"**b [x] " + robot + "** ", "b [x] " + robot + " ", "bold[b [x] " + robot + "]"},
		{emojiMarkup(robot, "1"), robot, "emoji[" + robot + "]1"},
		{emojiMarkup(star, "2"), star, "emoji[" + star + "]2"},
		{emojiMarkup(family, "3"), family, "emoji[" + family + "]3"},
		{emojiMarkup(flag, "4"), flag, "emoji[" + flag + "]4"},
		{emojiMarkup(keycap, "5"), keycap, "emoji[" + keycap + "]5"},
	}

	rng := rand.New(rand.NewPCG(1, 2))

	for range 50000 {
		var source, plain strings.Builder

		var want []string

		for range 1 + rng.IntN(10) {
			next := pieces[rng.IntN(len(pieces))]

			source.WriteString(next.source)
			plain.WriteString(next.plain)

			if next.entity != "" {
				want = append(want, strings.Split(next.entity, "|")...)
			}
		}

		got, entities := ParseMarkdown(source.String())
		if got != plain.String() {
			t.Fatalf("%q: plain = %q, want %q", source.String(), got, plain.String())
		}

		if described := describeEntities(t, got, entities); !slices.Equal(described, want) {
			t.Fatalf("%q: entities = %q, want %q", source.String(), described, want)
		}
	}
}
