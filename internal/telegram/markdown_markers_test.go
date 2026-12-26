package telegram

import (
	"slices"
	"strings"
	"testing"
)

type markerCase struct {
	name, input, plain string
	want               []string
}

func checkMarkerCases(t *testing.T, cases []markerCase) {
	t.Helper()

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

func TestParseMarkdown_UnderscoresInsideAWordStayAsWritten(t *testing.T) {
	for _, input := range []string{
		"user__profile__name", "имя_поля_тут", "имя__поля__тут", "か_な_", "1_000_000", "x²_a_",
		"__a__b", "__a___b", "a__b_", "a__b_ c", "_a__b", "__a__b__c__", "__a__b__c_",
		"_a my__b__c d_", "и\u0306_a_", "का__a__", "____a_",
	} {
		plain, entities := ParseMarkdown(input)
		if plain != input || len(entities) != 0 {
			t.Errorf("ParseMarkdown(%q) = %q with %q, want the text alone", input, plain, describeEntities(t, plain, entities))
		}
	}
}

func TestParseMarkdown_UnderscoresAroundAWordStillFormat(t *testing.T) {
	checkMarkerCases(t, []markerCase{
		{"beside punctuation", "(_a_), __b__.", "(a), b.", []string{"italic[a]", "underline[b]"}},
		{"identifier inside", "__my_var x__", "my_var x", []string{"underline[my_var x]"}},
		{"identifier in bold", "**user__profile__name**", "user__profile__name", []string{"bold[user__profile__name]"}},
		{"cyrillic identifier in bold", "**имя_поля_тут**", "имя_поля_тут", []string{"bold[имя_поля_тут]"}},
		{"identifier in a strike", "~~a__b__c~~", "a__b__c", []string{"strike[a__b__c]"}},
		{"cyrillic", "вот _это_ и __то__", "вот это и то", []string{"italic[это]", "underline[то]"}},
		{"inside another pair", "**_a_** ж**__b__**ж", "a жbж", []string{"italic[a]", "bold[a]", "underline[b]", "bold[b]"}},
		{"after an emoji", "\u2705\ufe0f_a_", "\u2705\ufe0fa", []string{"italic[a]"}},
		{"before an emoji", "__a__\u2705", "a\u2705", []string{"underline[a]"}},
		{"after a keycap", "1\ufe0f\u20e3_a_", "1\ufe0f\u20e3a", []string{"italic[a]"}},
		{"spare underscore after", "__a___", "a_", []string{"underline[a]"}},
		{"between code spans", "`a`__`a`_", "a__a_", []string{"code[a]", "code[a]"}},
	})
}

func TestParseMarkdown_BlanksToFillInStayAsWritten(t *testing.T) {
	for _, input := range []string{
		"name: _____ date: _____", "- name: _____\n- date: _____", "name: _____\n\ndate: _____",
		"name: _____, date: _____.", "(_____) or (_____)", "____ and _____", "_______ x _______",
		"____________ x _____", `\____ x \____`,
	} {
		plain, entities := ParseMarkdown(input)

		want := strings.ReplaceAll(input, `\`, "")
		if plain != want || len(entities) != 0 {
			t.Errorf("ParseMarkdown(%q) = %q with %q, want %q alone", input, plain, describeEntities(t, plain, entities), want)
		}
	}
}

func TestParseMarkdown_TextBesideABlankStillFormats(t *testing.T) {
	checkMarkerCases(t, []markerCase{
		{"italic and underline", "_a_: _____, __b__: _____", "a: _____, b: _____", []string{"italic[a]", "underline[b]"}},
		{"blanks in bold", "**name: _____ date: _____**", "name: _____ date: _____", []string{"bold[name: _____ date: _____]"}},
		{"three underscores", "___a___", "_a_", []string{"underline[_a]"}},
	})
}

func TestParseMarkdown_AsteriskBulletsStayBullets(t *testing.T) {
	checkMarkerCases(t, []markerCase{
		{
			"bold lead-ins", "* **Speed**: fast\n* **Size**: small\n* **Cost**: none",
			"* Speed: fast\n* Size: small\n* Cost: none",
			[]string{"bold[Speed]", "bold[Size]", "bold[Cost]"},
		},
		{"plain items", "* a\n* b", "* a\n* b", nil},
		{"windows line endings", "* a\r\n* b", "* a\n* b", nil},
		{"italic item", "* *a*\n* b", "* a\n* b", []string{"italic[a]"}},
		{"nested under a dash", "- a\n  * b\n    * c", "- a\n  * b\n    * c", nil},
		{"behind a dash on one line", "- * a\n- * b", "- * a\n- * b", nil},
		{"behind a number on one line", "1. * a\n2) * b", "1. * a\n2) * b", nil},
		{"behind a longer number", "12. * a\n13. * b", "12. * a\n13. * b", nil},
		{"behind a plus on one line", "+ * a\n+ * b", "+ * a\n+ * b", nil},
		{"behind a number with a parenthesis", "1) * a\n2) * b", "1) * a\n2) * b", nil},
		{"indented with a tab", "- x\n\t* a\n\t* b", "- x\n\t* a\n\t* b", nil},
		{"behind an asterisk on one line", "* * a\n* * b", "* * a\n* * b", nil},
		{"tab after the bullet", "*\ta\n\t*\tb", "*\ta\n\t*\tb", nil},
		{"alone on its line", "a\n*\nb\n*", "a\n*\nb\n*", nil},
		{"divider", "a\n* * *\nb", "a\n* * *\nb", nil},
		{"in a quote", "> * a\n> * b", "* a\n* b", []string{"quote[* a\n* b]"}},
		{"in a quote without a space", ">* a\n>* b", "* a\n* b", []string{"quote[* a\n* b]"}},
		{"in a nested quote", "> > * a\n> > * b", "> * a\n> * b", []string{"quote[> * a\n> * b]"}},
		{"after a fenced block", "```\nx\n```\n* a\n* b", "x\n* a\n* b", []string{"pre[x]"}},
		{"inside bold", "**a\n* b\n* c**", "a\n* b\n* c", []string{"bold[a\n* b\n* c]"}},
		{"inside code", "`a\n* b`", "a\n* b", []string{"code[a\n* b]"}},
		{"inside a link", "[a\n* b](x)", "a\n* b", []string{"url[a\n* b]x"}},
		{"inside brackets that are no link", "[a](x\n* y)", "[a](x\n* y)", nil},
	})
}

func TestParseMarkdown_AnAsteriskThatIsNoBulletStillFormats(t *testing.T) {
	checkMarkerCases(t, []markerCase{
		{"italic opens the line", "*a* b\n*c*", "a b\nc", []string{"italic[a]", "italic[c]"}},
		{"bold opens the line", "**a** b", "a b", []string{"bold[a]"}},
		{"spaces in the middle of a line", "2 * 3 * 4", "2  3  4", []string{"italic[ 3 ]"}},
		{"after an escaped quote marker", `\> * a * b`, ">  a  b", []string{"italic[ a ]"}},
	})
}

func TestParseMarkdown_BulletPlaceholderInTheSourceIsDropped(t *testing.T) {
	plain, entities := ParseMarkdown("a" + string(bulletHolder) + "b\n* c")
	if plain != "ab\n* c" || len(entities) != 0 {
		t.Errorf("ParseMarkdown = %q with %v, want %q alone", plain, entities, "ab\n* c")
	}
}

// Two spoiler markers anywhere outside a code block bring back the reading
// in which bullets and identifiers may lose their markers, because the one
// that keeps them can leave the text of a spoiler readable.
func TestParseMarkdown_ATextThatMayHoldASpoilerKeepsItHidden(t *testing.T) {
	for _, input := range []string{
		"* a || b\n* ||SECRET||",
		"* a || b\n* || SECRET ||",
		"* see *.go ||SECRET* is||",
		"* see *.go || SECRET* is ||",
		"* 5*x is the price, answer ||a*SECRET||",
		"* *.go\n\n||a *SECRET||",
		"x__a || b__y || SECRET ||",
		"имя_a || b_поля || SECRET ||",
		"**x__a || b__y || SECRET ||**",
		"_____ (_ || SECRET_ ||",
	} {
		plain, entities := ParseMarkdown(input)

		hidden := slices.ContainsFunc(describeEntities(t, plain, entities), func(entity string) bool {
			return strings.HasPrefix(entity, "spoiler[") && strings.Contains(entity, "SECRET")
		})
		if !hidden {
			t.Errorf("ParseMarkdown(%q) = %q with %q, want SECRET in a spoiler", input, plain, describeEntities(t, plain, entities))
		}
	}
}

func TestParseMarkdown_WhichBarsCountAsSpoilerMarkers(t *testing.T) {
	checkMarkerCases(t, []markerCase{
		{"one pair of bars", "* a || b\n* x__y__z", "* a || b\n* x__y__z", nil},
		{"three bars", "* a ||| b\n* c", "* a ||| b\n* c", nil},
		{"in a fenced block", "* a\n* b\n```\nx || y || z\n```", "* a\n* b\nx || y || z", []string{"pre[x || y || z]"}},
		{"in an indented block", "* a\n* b\n\n    x || y || z", "* a\n* b\n\nx || y || z", []string{"pre[x || y || z]"}},
		{"in a code span", "* a `x || y || z`\n* b", " a x || y || z\n b", []string{"italic[ a x || y || z\n]", "code[x || y || z]"}},
		{"in a code span, no bullets", "a `x || y || z` b", "a x || y || z b", []string{"code[x || y || z]"}},
	})
}

func TestParseMarkdown_AMarkerDoesNotCloseInsideCodeOrBold(t *testing.T) {
	checkMarkerCases(t, []markerCase{
		{"italic around code", "*a `*` b*", "a * b", []string{"italic[a * b]", "code[*]"}},
		{"bold around code", "**use `a**b` now**", "use a**b now", []string{"bold[use a**b now]", "code[a**b]"}},
		{"strike around code", "~~a `~~` b~~", "a ~~ b", []string{"strike[a ~~ b]", "code[~~]"}},
		{"underline around code", "__a `__` b__", "a __ b", []string{"underline[a __ b]", "code[__]"}},
		{"glob before code", "* see *.go, not `*_test.go`", "* see *.go, not *_test.go", []string{"code[*_test.go]"}},
		{"glob before code, dash list", "- see *.go, not `*_test.go`", "- see *.go, not *_test.go", []string{"code[*_test.go]"}},
		{
			"glob before an autolink", "*.go and <https://example.com/a*b>", "*.go and https://example.com/a*b",
			[]string{"url[https://example.com/a*b]https://example.com/a*b"},
		},
		{"product before bold", "* 2*3 is **six**", "* 2*3 is six", []string{"bold[six]"}},
		{"product before bold, dash list", "- 2*3 is **six**", "- 2*3 is six", []string{"bold[six]"}},
		{"bold inside an italic", "*a **b** c*", "a b c", []string{"italic[a b c]", "bold[b]"}},
		{"bold at the end of an italic", "*a **b***", "a b", []string{"italic[a b]", "bold[b]"}},
		{"bold inside a word", "*a**b**c*", "abc", []string{"italic[abc]", "bold[b]"}},
		{"underline inside an italic", "_a __b__ c_", "a b c", []string{"italic[a b c]", "underline[b]"}},
		{
			"bold around a backtick in a target", "**see [docs](https://example.com/`x) now** and `code`", "see docs now and code",
			[]string{"bold[see docs now]", "url[docs]https://example.com/`x", "code[code]"},
		},
		{
			"italic around a backtick in a title", "*see [docs](https://example.com \"the `x\") now* and `code`", "see docs now and code",
			[]string{"italic[see docs now]", "url[docs]https://example.com", "code[code]"},
		},
		{
			"glob before a link", "* see *.go in [x*](https://example.com/a*b)", "* see *.go in x*",
			[]string{"url[x*]https://example.com/a*b"},
		},
		{"glob before a custom emoji", "*.go ![*\ufe0f\u20e3](tg://emoji?id=5)", "*.go *\ufe0f\u20e3", []string{"emoji[*\ufe0f\u20e3]5"}},
		{"code inside the bold", "*a **b `**` c** d*", "a b ** c d", []string{"italic[a b ** c d]", "bold[b ** c]", "code[**]"}},
	})
}

// A doubled marker that CommonMark would not read as one half of a pair
// still closes a single one.
func TestParseMarkdown_ADoubledMarkerThatIsNoPairStillCloses(t *testing.T) {
	checkMarkerCases(t, []markerCase{
		{"no second half", "*Note**: x", "Note*: x", []string{"italic[Note]"}},
		{"second half opens", "*Note**: x **y**", "Note*: x y", []string{"italic[Note]", "bold[y]"}},
		{"punctuation after the first half", "*a**, *b**", "a, b**", []string{"italic[a]", "italic[, ]"}},
		{"punctuation before the second half", "*a **b.**c", "a b.*c", []string{"italic[a ]", "italic[b.]"}},
		{"space after the first half", "*a** b*c** d", "a bc** d", []string{"italic[a]", "italic[ b]"}},
		{"three asterisks", "*a ***b*** c*", "a b* c*", []string{"italic[a ]", "bold[b]"}},
	})
}

func TestParseMarkdown_CodeSpanClosesOnARunOfTheSameLength(t *testing.T) {
	checkMarkerCases(t, []markerCase{
		{"two backticks", "``a`` b", "a b", []string{"code[a]"}},
		{"a backtick inside", "``a ` b``", "a ` b", []string{"code[a ` b]"}},
		{"backticks at the edges", "`` `a` ``", "`a`", []string{"code[`a`]"}},
		{"one space goes on each side", "``  a  ``", " a ", []string{"code[ a ]"}},
		{"a space on one side stays", "`` a``", " a", []string{"code[ a]"}},
		{"only spaces stay", "``  ``", "  ", []string{"code[  ]"}},
		{"spaces inside one backtick stay", "` a `", " a ", []string{"code[ a ]"}},
		{"two backticks inside one", "`a `` b`", "a `` b", []string{"code[a `` b]"}},
		{"markup inside", "``**a** [b](c)``", "**a** [b](c)", []string{"code[**a** [b](c)]"}},
		{"a backslash before the end", "``C:\\``", "C:\\", []string{"code[C:\\]"}},
		{"an escaped backtick inside one", "`a\\`b`", "a\\`b", []string{"code[a\\`b]"}},
		{"an escaped backtick before two", "\\```a`` b", "`a b", []string{"code[a]"}},
		{"line break inside", "``a\nb``", "a\nb", []string{"code[a\nb]"}},
		{"no end", "``a` **b**", "``a` b", []string{"bold[b]"}},
		{"one backtick does not end at two", "`a`` **b**", "`a`` b", []string{"bold[b]"}},
		{"three do not end at one", "x ```**b**` y", "x ```b` y", []string{"bold[b]"}},
		{"one does not end at three", "x `**b**``` y", "x `b``` y", []string{"bold[b]"}},
		{"inside bold", "**a ``**`` b**", "a ** b", []string{"bold[a ** b]", "code[**]"}},
		{"inside a link text", "[a ``]`` b](https://example.com)", "a ``]`` b", []string{"url[a ``]`` b]https://example.com"}},
	})
}

func TestParseMarkdown_AQuoteMarkerInsideCodeOrALinkTextIsNoQuote(t *testing.T) {
	checkMarkerCases(t, []markerCase{
		{"code", "`> a`", "> a", []string{"code[> a]"}},
		{"code that is only the marker", "`>`", ">", []string{"code[>]"}},
		{"code without a space", "x\n`>= 1`", "x\n>= 1", []string{"code[>= 1]"}},
		{"code between two backticks", "``>>> a ` b``", ">>> a ` b", []string{"code[>>> a ` b]"}},
		{"code behind a dropped space", "`` > ` ``", "> `", []string{"code[> `]"}},
		{"code in bold", "**`> a` b**", "> a b", []string{"code[> a]", "bold[> a b]"}},
		{"code after an emoji line", "\U0001f642\n`> a`", "\U0001f642\n> a", []string{"code[> a]"}},
		{"code beside a spoiler", "`> a` ||b||", "> a b", []string{"code[> a]", "spoiler[b]"}},
		{"code after a quote", "> a\n`> b`", "a\n> b", []string{"quote[a]", "code[> b]"}},
		{"code in a quote", "> `> a`", "> a", []string{"code[> a]", "quote[> a]"}},
		{"code over two quoted lines", "> `a\n> b`", "a\nb", []string{"code[a\nb]", "quote[a\nb]"}},
		{"link text", "[> a](https://example.com)", "> a", []string{"url[> a]https://example.com"}},
	})
}

// Quotes are looked for once the markers are gone, so a ">" behind one would
// otherwise come to stand at the start of the line.
func TestParseMarkdown_AMarkerBeforeAQuoteSignKeepsIt(t *testing.T) {
	checkMarkerCases(t, []markerCase{
		{"bold", "**> a** b", "> a b", []string{"bold[> a]"}},
		{"italic", "x\n_> a_", "x\n> a", []string{"italic[> a]"}},
		{"spoiler", "||> a||", "> a", []string{"spoiler[> a]"}},
		{"bold in a quote", "> **a**", "a", []string{"bold[a]", "quote[a]"}},
		{"bold over a quote", "**x\n> a**", "x\na", []string{"bold[x\na]", "quote[a]"}},
	})
}

// The link reaches past the closing marker as long as the code block counts as
// part of its target. The text between the markers holds a shorter one.
func TestParseMarkdown_AMarkerMayCloseInsideATargetWithACodeBlock(t *testing.T) {
	checkMarkerCases(t, []markerCase{
		{"title", "**[a](b \"c)** ```x```\")", "a x\")", []string{"url[a]b \"c", "bold[a]", "pre[x]"}},
		{"angle brackets", "_[a](<b)_ ```x```>)", "a x>)", []string{"url[a]<b", "italic[a]", "pre[x]"}},
	})
}
