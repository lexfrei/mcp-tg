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
		case *tg.MessageEntityUnderline:
			out = append(out, fmt.Sprintf("underline[%s]", covered))
		case *tg.MessageEntitySpoiler:
			out = append(out, fmt.Sprintf("spoiler[%s]", covered))
		case *tg.MessageEntityStrike:
			out = append(out, fmt.Sprintf("strike[%s]", covered))
		case *tg.MessageEntityBlockquote:
			out = append(out, fmt.Sprintf("quote[%s]", covered))
		case *tg.MessageEntityPre:
			out = append(out, fmt.Sprintf("pre[%s]", covered))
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
		{"code inside the link text", "[a `]` b](https://example.com)", "a `]` b", []string{"url[a `]` b]https://example.com"}},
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

// A code block outranks the link whose target it would be part of, so
// nothing is a link there and every block keeps its own body.
func TestParseMarkdown_CodeBlockInsideALinkTargetIsNoLink(t *testing.T) {
	const later = " ```\nz\n```"

	cases := []struct {
		name, input, plain string
		want               []string
	}{
		{"backtick fence", "[a](x```\ny\n```)" + later, "[a](xy) z", []string{"pre[y]", "pre[z]"}},
		{"title", "[a](x \"```\ny\n```\")" + later, "[a](x \"y\") z", []string{"pre[y]", "pre[z]"}},
		{"angle brackets", "[a](<x```\ny\n```>)" + later, "[a](<xy>) z", []string{"pre[y]", "pre[z]"}},
		{"tilde fence", "[a](~~~\ny\n~~~)" + later, "[a](y) z", []string{"pre[y]", "pre[z]"}},
		{"indented block", "[a](x\n\n    y\n) b", "[a](x\n\ny\n) b", []string{"pre[y]"}},
		{"image", "![a](x```\ny\n```)" + later, "![a](xy) z", []string{"pre[y]", "pre[z]"}},
		{"no text", "[](```\ny\n```)" + later, "[](y) z", []string{"pre[y]", "pre[z]"}},
		{"markup in the text", "[**a**](```\ny\n```)" + later, "[a](y) z", []string{"bold[a]", "pre[y]", "pre[z]"}},
		{"autolink", "<https://example.com/```\ny\n```>" + later, "<https://example.com/y> z", []string{"pre[y]", "pre[z]"}},
		{
			"block in the text only", "[a ```\ny\n```](https://example.com)" + later, "a y z",
			[]string{"url[a y]https://example.com", "pre[y]", "pre[z]"},
		},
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
		})
	}
}

func TestParseMarkdown_CodeBlockInsideACustomEmojiTargetIsRefused(t *testing.T) {
	input := emojiMarkup(robot, "5```\ny\n```") + " ```\nz\n```"

	err := ValidateMarkdown(input)
	if !errors.Is(err, ErrCustomEmojiID) {
		t.Errorf("ValidateMarkdown = %v, want ErrCustomEmojiID", err)
	}

	plain, entities := ParseMarkdown(input)
	if want := emojiMarkup(robot, "5y") + " z"; plain != want {
		t.Errorf("plain = %q, want %q", plain, want)
	}

	if got, want := describeEntities(t, plain, entities), []string{"pre[y]", "pre[z]"}; !slices.Equal(got, want) {
		t.Errorf("entities = %q, want %q", got, want)
	}
}

func TestParseMarkdown_LinkTargetWithParentheses(t *testing.T) {
	cases := []struct{ name, target, url, rest string }{
		{"balanced", "https://example.com/x_(y)", "https://example.com/x_(y)", ""},
		{"text after the pair", "https://example.com/x_(y)#z", "https://example.com/x_(y)#z", ""},
		{"nested", "https://example.com/((a)(b))c", "https://example.com/((a)(b))c", ""},
		{"space in the target", "https://example.com/a b (1).pdf", "https://example.com/a b (1).pdf", ""},
		{"escaped pair", `https://example.com/\(y\)`, "https://example.com/(y)", ""},
		{"escaped closing one of a pair", `https://example.com/x_(y\)`, "https://example.com/x_(y)", ""},
		{"escaped opening one of a pair", `https://example.com/x_\(y)`, "https://example.com/x_(y)", ""},
		{"escaped opening one", `https://example.com/\(y`, "https://example.com/(y", ""},
		{"no pair, other escapes stay", `https://example.com/a\_b\\c`, `https://example.com/a\_b\\c`, ""},
		{"unbalanced", "https://example.com/x_(y", "https://example.com/x_(y", ""},
		{"many unbalanced", strings.Repeat("(", 40) + "a", strings.Repeat("(", 40) + "a", ""},
		{"unbalanced, with a parenthesis later on", "https://example.com/x_(y", "https://example.com/x_(y", " (see) :)"},
		{"unbalanced, before a line break", "https://example.com/x_(y", "https://example.com/x_(y", "\n:)"},
		{"nothing after it is eaten", "https://example.com", "https://example.com", " (see)"},
		{"two pairs, then prose in parentheses", "https://example.com/(a)(b)", "https://example.com/(a)(b)", "(see)"},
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

func TestParseMarkdown_LinkTargetInAngleBracketsOrWithATitle(t *testing.T) {
	const url = "https://example.com"

	cases := []struct{ name, target, url, rest string }{
		{"angle brackets", "<https://example.com>", url, ""},
		{"space inside them", "<https://example.com/a b>", url + "/a b", ""},
		{"parentheses inside them", "<https://example.com/a)b>", url + "/a)b", " (c)"},
		{"escapes inside them", `<https://example.com/\<a\>\)>`, url + "/<a>)", ""},
		{"spaces around them", " <https://example.com> ", url, ""},
		{"nothing inside them", "<>", "<>", ""},
		{"text after them", "<https://example.com>/a", "<https://example.com>/a", ""},
		{"double quotes", `https://example.com "title"`, url, ""},
		{"single quotes", "https://example.com 'title'", url, ""},
		{"empty title", `https://example.com ""`, url, ""},
		{"spaces around the title", "https://example.com \t \"title\" ", url, ""},
		{"angle brackets and a title", `<https://example.com/a b> "title"`, url + "/a b", ""},
		{"parentheses in the title", `https://example.com "a (b) c"`, url, ""},
		{"one parenthesis in the title", `https://example.com "a) b"`, url, " c)"},
		{"escaped quote in the title", `https://example.com "a \" b"`, url, ""},
		{"title behind parentheses", `https://example.com/x_(y) "title"`, url + "/x_(y)", ""},
		{"title behind an unbalanced one", `https://example.com/x_(y "title"`, url + "/x_(y", ""},
		{"spaces in the target", `a b (1).pdf "title"`, "a b (1).pdf", ""},
		{"no space before the quote", `https://example.com/"a"`, url + `/"a"`, ""},
		{"text after the quote", `https://example.com/ "a" b`, url + `/ "a" b`, ""},
		{"title alone", `"title"`, `"title"`, ""},
		{"title alone behind a space", ` "title"`, ` "title"`, ""},
		{"title in parentheses is part of the target", "report (1)", "report (1)", ""},
		{"escaped parenthesis in a URL", `https://example.com/x\)`, url + "/x)", ""},
		{"two of them", `https://example.com/x\)\)y`, url + "/x))y", " (z)"},
		{"escaped one behind a pair", `https://example.com/(x)\)`, url + "/(x))", ""},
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

// The markup of a text that may hold a spoiler takes the same characters
// as before, so only what the link points to changes there.
func TestParseMarkdown_LinkTargetBesideASpoiler(t *testing.T) {
	checkMarkerCases(t, []markerCase{
		{"angle brackets", "[a](<https://example.com>) ||x||", "a x", []string{"url[a]https://example.com", "spoiler[x]"}},
		{"title", `[a](https://example.com "b") ||x||`, "a x", []string{"url[a]https://example.com", "spoiler[x]"}},
		{"hidden text in the target", "[a](<b) ||x||>)", "a x>)", []string{"url[a]<b", "spoiler[x]"}},
		{"parenthesis in the title", `[a](b "c) ||x||")`, `a x")`, []string{`url[a]b "c`, "spoiler[x]"}},
		{"escaped parenthesis", `[a](https://example.com/x\)) ||x||`, "a) x", []string{`url[a]https://example.com/x\`, "spoiler[x]"}},
		{"line break", "[a](b\nc) ||x||", "a x", []string{"url[a]b\nc", "spoiler[x]"}},
	})
}

func TestParseMarkdown_ALineBreakInTheTargetMakesItNoLink(t *testing.T) {
	const docs = "url[docs]https://example.com"

	checkMarkerCases(t, []markerCase{
		{"in the target", "a[x](\n b**)", "a[x](\n b**)", nil},
		{"before the title", "[a](b\n\"c\")", "[a](b\n\"c\")", nil},
		{"in the title", "[a](b \"c\nd\")", "[a](b \"c\nd\")", nil},
		{"in angle brackets", "[a](<b\nc>)", "[a](<b\nc>)", nil},
		{"behind a backslash in angle brackets", "[a](<b\\\nc>)", "[a](<b\nc>)", nil},
		{"after an unbalanced parenthesis", "[a](b_(c\nd)", "[a](b_(c\nd)", nil},
		{"unclosed target before a link", "[a](b\n[docs](https://example.com)", "[a](b\ndocs", []string{docs}},
	})

	err := ValidateMarkdown("![x](tg://emoji?id=5\n6)")
	if !errors.Is(err, ErrCustomEmojiID) {
		t.Errorf("ValidateMarkdown = %v, want ErrCustomEmojiID", err)
	}
}

func TestParseMarkdown_CustomEmojiTargetReadsLikeALinkTarget(t *testing.T) {
	want := []string{"emoji[" + robot + "]5"}

	checkMarkerCases(t, []markerCase{
		{"angle brackets", "![" + robot + "](<tg://emoji?id=5>)", robot, want},
		{"title", "![" + robot + `](tg://emoji?id=5 "a")`, robot, want},
	})

	err := ValidateMarkdown("[a](<tg://emoji?id=5>)")
	if !errors.Is(err, ErrCustomEmojiNotImage) {
		t.Errorf("ValidateMarkdown = %v, want ErrCustomEmojiNotImage", err)
	}
}

// A target with no "(" ends at its first ")", even after a backslash.
func TestParseMarkdown_LinkTargetDoesNotReachIntoProse(t *testing.T) {
	const docs = "url[b]https://example.com"

	cases := []struct {
		input, plain string
		want         []string
	}{
		{`[a](b\)`, "a", []string{`url[a]b\`}},
		{`[a](C:\d\) and (c)`, "a and (c)", []string{`url[a]C:\d\`}},
		{`[a](C:\d\),[b](https://example.com)`, "a,b", []string{`url[a]C:\d\`, docs}},
		{`([a](C:\d\),[b](https://example.com))`, "(a,b)", []string{`url[a]C:\d\`, docs}},
		{"[a](x_((y)z) w", "az) w", []string{"url[a]x_((y"}},
		{"[a](x_(y), [b](https://example.com))", "a, b)", []string{"url[a]x_(y", docs}},
		{"([a](x_(y),[b](https://example.com)))", "(a,b))", []string{"url[a]x_(y", docs}},
		{"[a](x_(y)```\nz\n```)", "az)", []string{"url[a]x_(y", "pre[z]"}},
		{"([a](https://example.com/x_(y)))", "(a)", []string{"url[a]https://example.com/x_(y)"}},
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

// Telegram drops a link to an e-mail address without an error and sends its text alone.
func TestValidateMarkdown_RefusesALinkThatWouldBeALogin(t *testing.T) {
	for text, target := range map[string]string{
		"[x](a@example.com)":                         "a@example.com",
		"see [x](mailto:a@example.com?subject=b).":   "mailto:a@example.com?subject=b",
		"[x]( <a@example.com> \"title\")":            "a@example.com",
		"**[x](a@example.com)**":                     "a@example.com",
		"> [*x*](a@example.com)":                     "a@example.com",
		"![x](a@example.com)":                        "a@example.com",
		"[y](https://example.com) [x](a@b.example/)": "a@b.example/",
		"||x|| [x](a@example.com)":                   "a@example.com",
		"[x](mailto:a@example.com,b@example.com)":    "mailto:a@example.com,b@example.com",
		"[x](mailto:a@localhost)":                    "mailto:a@localhost",
		"[x](@name)":                                 "@name",
	} {
		want := fmt.Sprintf("the link target %q is not usable: a link of a text opens a web or a tg address, "+
			"so write an e-mail address as text", target)

		err := ValidateMarkdown(text)
		if err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("ValidateMarkdown(%q) = %v, want %q", text, err, want)
		}
	}
}

func TestValidateMarkdown_AcceptsAnyOtherAt(t *testing.T) {
	for _, text := range []string{
		"[x](https://a@example.com/)",
		"[x](https://example.com/@name)",
		"[x](example.com/@name)",
		"[x](example.com?mail=a@example.com)",
		"[x](/path)",
		"[a@example.com](https://example.com)",
		"a@example.com",
		"<mailto:a@example.com>",
		"`[x](a@example.com)`",
		`\[x](a@example.com)`,
		"[](a@example.com)",
	} {
		err := ValidateMarkdown(text)
		if err != nil {
			t.Errorf("ValidateMarkdown(%q) = %v, want nil", text, err)
		}
	}
}

func TestValidateMarkdown_IgnoresABadEmojiSpellingInCode(t *testing.T) {
	err := ValidateMarkdown("use ![alt] as `![x](tg://emoji?id=N)` ok")
	if err != nil {
		t.Errorf("ValidateMarkdown = %v, want nil", err)
	}
}

// The underscore closes inside the brackets there, so the message holds no link
// that the emoji could be part of.
func TestCustomEmojiInBracketsThatAreNoLinkIsSent(t *testing.T) {
	input := "||x|| _[" + emojiMarkup(robot, "5") + "_](https://example.com)"

	err := ValidateMarkdown(input)
	if err != nil {
		t.Errorf("ValidateMarkdown = %v, want nil", err)
	}

	plain, entities := ParseMarkdown(input)
	if want := "x [" + robot + "](https://example.com)"; plain != want {
		t.Errorf("plain = %q, want %q", plain, want)
	}

	want := []string{"spoiler[x]", "italic[[" + robot + "]", "emoji[" + robot + "]5"}
	if got := describeEntities(t, plain, entities); !slices.Equal(got, want) {
		t.Errorf("entities = %q, want %q", got, want)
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
		"_[" + emoji + "_](https://example.com)",
		"![a " + emoji + "](tg://emoji?id=6)",
		"[" + emojiMarkup(robot, "]") + " a](https://example.com)",
	} {
		err := ValidateMarkdown(input)
		if !errors.Is(err, ErrCustomEmojiInLink) {
			t.Errorf("ValidateMarkdown(%q) = %v, want ErrCustomEmojiInLink", input, err)
		}
	}

	plain, entities := ParseMarkdown("[" + emoji + "](https://example.com)")
	if want := "[" + emoji + "](https://example.com)"; plain != want || len(entities) != 0 {
		t.Errorf("ParseMarkdown = %q with %d entities, want %q with none", plain, len(entities), want)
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
		{"`a](b)` ", "a](b) ", "code[a](b)]"},
		{"`c\\d" + robot + "[` ", "c\\d" + robot + "[ ", "code[c\\d" + robot + "[]"},
		{"[docs](https://example.com)", "docs", "url[docs]https://example.com"},
		{"[x](https://example.com/a_(b)_(c))", "x", "url[x]https://example.com/a_(b)_(c)"},
		{"[x](https://example.com/(a) ", "x ", "url[x]https://example.com/(a"},
		{"[[1] " + family + "](https://example.com)", "[1] " + family, "url[[1] " + family + "]https://example.com"},
		{"[`]`" + robot + `\]` + "](https://example.com)", "`]`" + robot + "]", "url[`]`" + robot + "]]https://example.com"},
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
				want = append(want, next.entity)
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
