package telegram

import (
	"slices"
	"strings"
	"testing"
	"time"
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

func TestParseMarkdown_AsteriskBulletsStayBullets(t *testing.T) {
	checkMarkerCases(t, []markerCase{
		{
			"bold lead-ins", "* **Speed**: fast\n* **Size**: small\n* **Cost**: none",
			"* Speed: fast\n* Size: small\n* Cost: none",
			[]string{"bold[Speed]", "bold[Size]", "bold[Cost]"},
		},
		{"plain items", "* a\n* b", "* a\n* b", nil},
		{"italic item", "* *a*\n* b", "* a\n* b", []string{"italic[a]"}},
		{"nested under a dash", "- a\n  * b\n  * c", "- a\n  * b\n  * c", nil},
		{"in a quote", "> * a\n> * b", "* a\n* b", []string{"quote[* a\n* b]"}},
		{"code after a glob", "* matches *.go, not `*_test.go`", "* matches *.go, not *_test.go", []string{"code[*_test.go]"}},
		{
			"autolink after a glob", "* *.go and <https://example.com/a*b>", "* *.go and https://example.com/a*b",
			[]string{"url[https://example.com/a*b]https://example.com/a*b"},
		},
		{
			"link after a glob", "* *.go and [x*](https://example.com/a*b)", "* *.go and x*",
			[]string{"url[x*]https://example.com/a*b"},
		},
		{"spoiler after an asterisk", "* 5*x is the price, answer ||a*b||", "* 5*x is the price, answer a*b", []string{"spoiler[a*b]"}},
		{"emoji after a glob", "* *.go ![*\ufe0f\u20e3](tg://emoji?id=5)", "* *.go *\ufe0f\u20e3", []string{"emoji[*\ufe0f\u20e3]5"}},
		{"tab after the bullet", "*\ta\n*\tb", "*\ta\n*\tb", nil},
	})
}

func TestParseMarkdown_AMarkerBesideWhitespaceIsLiteral(t *testing.T) {
	for _, marker := range []string{"*", "_", "**", "__", "~~"} {
		for _, form := range []string{"x M a M y", "x M a* y", "x M aM y", "x Ma M y", "M a\nM b", "M\u00a0a M", "Ma\nM", "Mж M"} {
			input := strings.ReplaceAll(form, "M", marker)

			plain, entities := ParseMarkdown(input)
			if plain != input || len(entities) != 0 {
				t.Errorf("ParseMarkdown(%q) = %q with %v, want the text alone", input, plain, entities)
			}
		}
	}

	for _, input := range []string{"2 * 3 * 4", "* * *", "f(*args, **kwargs)", "5* and 6*"} {
		if plain, entities := ParseMarkdown(input); plain != input || len(entities) != 0 {
			t.Errorf("ParseMarkdown(%q) = %q with %v, want the text alone", input, plain, entities)
		}
	}
}

func TestParseMarkdown_AMarkerBesideWordsStillFormats(t *testing.T) {
	checkMarkerCases(t, []markerCase{
		{"asterisk in a word", "2*3*4", "234", []string{"italic[3]"}},
		{"double asterisk in a word", "ж**a**ж", "жaж", []string{"bold[a]"}},
		{"tildes in a word", "x~~a~~y", "xay", []string{"strike[a]"}},
		{"punctuation before the closing marker", "**Note:**text", "Note:text", []string{"bold[Note:]"}},
		{"no space in a spaced text", "a * *b* * c", "a * b * c", []string{"italic[b]"}},
	})
}

func TestParseMarkdown_AMarkerClosesAtItsOwnPair(t *testing.T) {
	checkMarkerCases(t, []markerCase{
		{"spaced marker inside", "*a * b*", "a * b", []string{"italic[a * b]"}},
		{"spaced doubled marker inside", "**a ** b**", "a ** b", []string{"bold[a ** b]"}},
		{"bold inside", "*a **b** c*", "a b c", []string{"italic[a b c]", "bold[b]"}},
		{"bold at the end", "*a **b***", "a b", []string{"italic[a b]", "bold[b]"}},
		{"bold in a word inside", "*a**b**c*", "abc", []string{"italic[abc]", "bold[b]"}},
		{"bold opened in a word inside", "*a**b** c*", "ab c", []string{"italic[ab c]", "bold[b]"}},
		{"closed by half of a doubled marker", "*a**b** c**", "ab c*", []string{"italic[ab c]", "bold[b]"}},
		{"doubled marker before punctuation", "*Note**: x", "Note*: x", []string{"italic[Note]"}},
		{"code inside", "**use `a**b` now**", "use a**b now", []string{"bold[use a**b now]", "code[a**b]"}},
		{"code in a spoiler inside", "*a ||b `*c*` d|| e*", "a b *c* d e", []string{"italic[a b *c* d e]", "spoiler[b *c* d]", "code[*c*]"}},
		{"escape in a spoiler that ends inside code", "||`*a\\*||`", "`*a*`", []string{"spoiler[`*a*]"}},
		{"bars after a spoiler inside", "*q ||a||w* x||", "q aw x||", []string{"italic[q aw]", "spoiler[a]"}},
		{"doubled marker between punctuation inside", `*a (**"b"**) c*`, `a ("b") c`, []string{`italic[a ("b") c]`, `bold["b"]`}},
		{"tight spoiler before more bars", "||a||b||", "ab||", []string{"spoiler[a]"}},
		{"bars between two pairs", "*a || b* or *c || d*", "a || b or c || d", []string{"italic[a || b]", "italic[c || d]"}},
		{"doubled marker in a word inside", "*a**b*", "a**b", []string{"italic[a**b]"}},
		{"four markers in a word", "*a****b", "a***b", []string{"italic[a]"}},
		{"underlined inside", "_a __b__ c_", "a b c", []string{"italic[a b c]", "underline[b]"}},
		{"italic inside", "*a *b* c*", "a b c", []string{"italic[a b c]", "italic[b]"}},
		{"italics ending together", "*a *b**", "a b", []string{"italic[a b]", "italic[b]"}},
		{"unpaired opener before a pair", "*a *b*", "*a b", []string{"italic[b]"}},
		{"bold inside bold", "**a **b** c**", "a b c", []string{"bold[a b c]", "bold[b]"}},
		{"unpaired doubled opener before a pair", "**a **b**", "**a b", []string{"bold[b]"}},
		{"escaped marker inside", `*a \* b*`, "a * b", []string{"italic[a * b]"}},
		{"lone asterisk in bold", "**a * b**", "a * b", []string{"bold[a * b]"}},
	})
}

func TestParseMarkdown_UnderscoresInsideWordsAreLiteral(t *testing.T) {
	for _, input := range []string{
		"user__profile__name", "x__a__y", "имя_поля_тут", "имя__поля__тут", "__a__b", "a__b_", "a_b_",
		"(__(a_)", "и\u0306_a_", "か_な_", "1_000_000", "_a__b", "x² _a_² y",
	} {
		plain, entities := ParseMarkdown(input)
		if plain != input || len(entities) != 0 {
			t.Errorf("ParseMarkdown(%q) = %q with %v, want the text alone", input, plain, entities)
		}
	}

	checkMarkerCases(t, []markerCase{
		{"whole identifier", "_foo_bar_baz_", "foo_bar_baz", []string{"italic[foo_bar_baz]"}},
		{"underlined identifier", "__a__b__", "a__b", []string{"underline[a__b]"}},
		{"beside punctuation", "(_a_), __b__.", "(a), b.", []string{"italic[a]", "underline[b]"}},
		{"doubled between code spans", "`a`__`a`_", "a__a_", []string{"code[a]", "code[a]"}},
		{"after an emoji", "\u2705\ufe0f_a_", "\u2705\ufe0fa", []string{"italic[a]"}},
		{"after a keycap", "1\ufe0f\u20e3_a_", "1\ufe0f\u20e3a", []string{"italic[a]"}},
		{"rest of a closing run", "_a__.b_", "a_.b_", []string{"italic[a]"}},
	})
}

func TestValidateMarkdown_MarkerRunsAreNotCubic(t *testing.T) {
	for _, unit := range []string{
		"*a ", "**a ", "*a **b ", "_a ", "a*", "a**", "*", "_", "* ", "* **a**: b\n", "*a *b* ",
		"*a [", "*a `", "*a ||b ", "*a <",
	} {
		source := strings.Repeat(unit, MaxMarkdownSource/len(unit))
		if elapsed := parseTime(t, source, 10*time.Second); elapsed > 10*time.Second {
			t.Errorf("%q at the cap took %v", unit, elapsed)
		}
	}

	mixed := strings.Repeat("*a ", MaxMarkdownSource/6) + strings.Repeat("[", MaxMarkdownSource/6) + strings.Repeat("a* ", MaxMarkdownSource/9)
	if elapsed := parseTime(t, mixed, 10*time.Second); elapsed > 10*time.Second {
		t.Errorf("brackets in nested pairs at the cap took %v", elapsed)
	}

	const depth = MaxMarkdownSource / 6

	nested := strings.Repeat("*a ", depth) + strings.Repeat("a* ", depth)
	if elapsed := parseTime(t, nested, 10*time.Second); elapsed > 10*time.Second {
		t.Errorf("nested pairs at the cap took %v", elapsed)
	}
}
