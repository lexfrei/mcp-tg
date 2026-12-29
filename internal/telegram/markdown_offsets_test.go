package telegram

import (
	"errors"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

func TestParseMarkdown_EntityAroundAFencedBlockCoversAllOfIt(t *testing.T) {
	cases := []struct {
		name, input, plain string
		want               []string
	}{
		{"quote", "> ```\ncode\n```", "code", []string{"quote[code]", "pre[code]"}},
		{"bold with text around", "**x ```\ncode\n``` y**", "x code y", []string{"bold[x code y]", "pre[code]"}},
		{
			"two blocks and a later entity", "**```\nab" + robot + "\n``` ```\ncd\n```** *z*", "ab" + robot + " cd z",
			[]string{"bold[ab" + robot + " cd]", "pre[ab" + robot + "]", "pre[cd]", "italic[z]"},
		},
		{"entity before the block", "**a** ```\ncode\n```", "a code", []string{"bold[a]", "pre[code]"}},
		{"entity that ends where the block begins", "**a**```\ncode\n```", "acode", []string{"bold[a]", "pre[code]"}},
		{"one-character block", "**x ```\nc\n```**", "x c", []string{"bold[x c]", "pre[c]"}},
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

func TestParseMarkdown_FencedBlockInAQuoteLosesTheQuotePrefixes(t *testing.T) {
	cases := []struct {
		name, input, plain string
		want               []string
	}{
		{"after a quoted line", "> a\n> ```\n> x\n> ```", "a\nx", []string{"quote[a\nx]", "pre[x]"}},
		{"tilde fence with a language", "> ~~~go\n> x\n> ~~~\n> b", "x\nb", []string{"quote[x\nb]", "pre[x]"}},
		{"no space after the marker", ">```\n>x\n>\n>y\n>```", "x\n\ny", []string{"quote[x\n\ny]", "pre[x\n\ny]"}},
		{"indentation in the code stays", "> ```\n>   x\n> ```", "  x", []string{"quote[  x]", "pre[  x]"}},
		{"fence after text", "> a ```\n> x\n> ```", "a x", []string{"quote[a x]", "pre[x]"}},
		{
			"second fence on the closing line", "> ```\n> x\n> ``` ```\n> y\n> ```", "x y",
			[]string{"quote[x y]", "pre[x]", "pre[y]"},
		},
		{"one level of a nested quote", "> > ```\n> > x\n> ```", "> > x", []string{"quote[> > x]", "pre[> x]"}},
		{"unprefixed code", "> ```\n$ cat\n> x\n```", "$ cat\n> x", []string{"quote[$ cat\n> x]", "pre[$ cat\n> x]"}},
		{"bare marker in unprefixed code", "> ```\nx\n>\ny\n```", "x\n>\ny", []string{"quote[x\n>\ny]", "pre[x\n>\ny]"}},
		{"unprefixed code, closed on a quoted line", "> ```\nx\n> ```", "x", []string{"quote[x]", "pre[x]"}},
		{"unprefixed closing line", "> ```\n> x\n```", "x", []string{"quote[x]", "pre[x]"}},
		{"not in a quote", "```\n> x\n> ```", "> x\n> ", []string{"pre[> x\n> ]"}},
		{"escaped marker", "\\> ```\n> x\n```", "> > x", []string{"pre[> x]"}},
		{"line that only looks quoted inside code", "```\n> a``` ```\n> b\n```", "> a > b", []string{"pre[> a]", "pre[> b]"}},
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

func TestParseMarkdown_IndentedAndFencedBlocksKeepTheirBodies(t *testing.T) {
	const fenced = "```go\nb\n```"

	cases := []struct {
		name, input, plain string
		want               []string
	}{
		{"indented first", "    a\n\n" + fenced, "a\n\nb", []string{"pre[a]", "pre[b]"}},
		{"fenced first", fenced + "\n\n    a", "b\n\na", []string{"pre[b]", "pre[a]"}},
		{
			"alternating", "    a\n\n" + fenced + " - " + fenced + "\n\n    c\n    d\n\n~~~\ne\n~~~", "a\n\nb - b\n\nc\nd\n\ne",
			[]string{"pre[a]", "pre[b]", "pre[b]", "pre[c\nd]", "pre[e]"},
		},
		{"fence inside an indented line", "    a ```b``` c\n\n    d", "    a b c\n\nd", []string{"pre[b]", "pre[d]"}},
		{"fence on the line after indented code", "    a\n    c ```b```", "a\n    c b", []string{"pre[a]", "pre[b]"}},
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

func TestParseMarkdown_FenceIndentationIsNotPartOfTheCode(t *testing.T) {
	cases := []struct {
		name, input, plain string
		want               []string
	}{
		{"list item", "- a\n  ```\n  x\n  ```\n- b", "- a\nx\n- b", []string{"pre[x]"}},
		{"deeper code", "  ```go\n  x\n    y\n\n  z\n  ```", "x\n  y\n\nz", []string{"pre[x\n  y\n\nz]"}},
		{"shallower code", "   ```\n x\ny\n   ```", "x\ny", []string{"pre[x\ny]"}},
		{"four spaces after a blank line", "1. a\n\n    ```\n    x\n    ```", "1. a\n\nx", []string{"pre[x]"}},
		{"four spaces after code", "    a\n    ```\n    x\n    ```", "a\nx", []string{"pre[a]", "pre[x]"}},
		{"closing fence deeper", " ```\n x\n    ```", "x", []string{"pre[x]"}},
		{"closing fence not indented", "  ```\n  x\n```", "x", []string{"pre[x]"}},
		{"tabs", "\t~~~\n\tx\n\t\ty\n\t~~~", "x\n\ty", []string{"pre[x\n\ty]"}},
		{"tab in the code under spaces", "  ```\n\tx\n  ```", "\tx", []string{"pre[\tx]"}},
		{"in a quote", "> - a\n>   ```\n>   x\n>   ```", "- a\nx", []string{"quote[- a\nx]", "pre[x]"}},
		{"in a quote with no space", ">  ```\n>  x\n>  ```", "x", []string{"quote[x]", "pre[x]"}},
		{"on one line", "  ```x``` ```y```", "x y", []string{"pre[x]", "pre[y]"}},
		{"only spaces between the fences", "  ```   ``` a", "    a", []string{"pre[   ]"}},
		{"unclosed", "a\n  ``` x", "a\n  ``` x", nil},
		{"fence after text", "a   ```\n   x\n   ```", "a      x", []string{"pre[   x]"}},
		{"fence at the margin", "```\n  x\n  ```", "  x", []string{"pre[  x]"}},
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

func TestParseMarkdown_FenceClosesOnARunAtLeastAsLong(t *testing.T) {
	cases := []struct {
		name, input, plain string
		want               []string
	}{
		{"four backticks", "````\nx\n````", "x", []string{"pre[x]"}},
		{"four tildes", "~~~~\nx\n~~~~", "x", []string{"pre[x]"}},
		{"shorter block inside", "````md\n```go\ny\n```\n````\nz", "```go\ny\n```\nz", []string{"pre[```go\ny\n```]"}},
		{"shorter tilde block inside", "~~~~\n~~~\ny\n~~~\n~~~~", "~~~\ny\n~~~", []string{"pre[~~~\ny\n~~~]"}},
		{"two levels inside", "`````\n````\n```\ny\n```\n````\n`````", "````\n```\ny\n```\n````", []string{"pre[````\n```\ny\n```\n````]"}},
		{"longer closing fence", "```\nx\n`````\ny", "x\ny", []string{"pre[x]"}},
		{"tildes not closed by backticks", "~~~\nx\n```\ny\n~~~", "x\n```\ny", []string{"pre[x\n```\ny]"}},
		{"backticks not closed by tildes", "```\nx\n~~~~\ny\n```", "x\n~~~~\ny", []string{"pre[x\n~~~~\ny]"}},
		{"in a quote", "> ````\n> ```\n> y\n> ```\n> ````", "```\ny\n```", []string{"quote[```\ny\n```]", "pre[```\ny\n```]"}},
		{"in a list", "  ````\n  ```\n  y\n  ```\n  ````", "```\ny\n```", []string{"pre[```\ny\n```]"}},
		{"on one line", "````a ``` b````", "a ``` b", []string{"pre[a ``` b]"}},
		{"closing fence too short", "~~~~\nx\n~~~", "~~~~\nx\n~~~", nil},
		{"unclosed, then a block", "```` a\n~~~\nx\n~~~", "```` a\nx", []string{"pre[x]"}},
		{"tail of an unclosed run", "`````` a ```", "`````` a ```", nil},
		{"a run alone", "a `````` b", "a `````` b", nil},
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

func TestParseMarkdown_WindowsLineEndingsReadAsLineFeeds(t *testing.T) {
	for _, source := range []string{
		"```go\nx\n\ny\n```", "    a\n    b\n\n~~~\nc\n~~~", "> a\n>\n> ```\n> x\n> ```\nb", "- a\n  ```\n  x\n  ```\n**b\nc** d",
	} {
		wantPlain, want := ParseMarkdown(source)

		plain, entities := ParseMarkdown(strings.ReplaceAll(source, "\n", "\r\n"))
		if plain != wantPlain {
			t.Errorf("%q with CRLF: plain = %q, want %q", source, plain, wantPlain)
		}

		if got := describeEntities(t, plain, entities); !slices.Equal(got, describeEntities(t, wantPlain, want)) {
			t.Errorf("%q with CRLF: entities = %q", source, got)
		}
	}
}

func TestParseMarkdown_ClosingFenceIndentationIsNotPartOfTheCode(t *testing.T) {
	cases := []struct {
		name, input, plain string
		want               []string
	}{
		{"at the margin", "```\nx\n  ```", "x", []string{"pre[x]"}},
		{"tab", "```\nx\n\t```", "x", []string{"pre[x]"}},
		{"blank last line stays", "```\nx\n  \n  ```", "x\n  ", []string{"pre[x\n  ]"}},
		{"in a quote", "> ```\n> x\n>   ```", "x", []string{"quote[x]", "pre[x]"}},
		{"on a quoted line after unquoted code", "> ```\nx\n>   ```", "x", []string{"quote[x]", "pre[x]"}},
		{"after code on its line", "```\nx\n  y```", "x\n  y", []string{"pre[x\n  y]"}},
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

func TestParseMarkdown_FenceInAListItemOpenedOnItsMarkerLine(t *testing.T) {
	cases := []struct {
		name, input, plain string
		want               []string
	}{
		{"bullet", "- ```go\n  x\n    y\n  ```\n- b", "- x\n  y\n- b", []string{"pre[x\n  y]"}},
		{"number", "10. ```\n    x\n    ```", "10. x", []string{"pre[x]"}},
		{"number with a parenthesis", "1) ```\n   x\n   ```", "1) x", []string{"pre[x]"}},
		{"nested item", "- a\n  * ~~~\n    x\n    ~~~", "- a\n  * x", []string{"pre[x]"}},
		{"item inside an item on one line", "- + ```\n    x\n    ```", "- + x", []string{"pre[x]"}},
		{"code at the margin", "- ```\nx\n```", "- x", []string{"pre[x]"}},
		{"code indented by less", "10. ```\n  x\n```", "10. x", []string{"pre[x]"}},
		{"in a quote", "> - ```\n>   x\n>   ```", "- x", []string{"quote[- x]", "pre[x]"}},
		{"too many digits for a marker", "1234567890. ```\n x\n```", "1234567890.  x", []string{"pre[ x]"}},
		{"not a marker", "a. ```\n   x\n```", "a.    x", []string{"pre[   x]"}},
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

func TestParseMarkdown_MarkupAroundNothingStaysAsWritten(t *testing.T) {
	for _, text := range []string{
		"a ** b", "2 ** 3", "****", "a **** b", "a __ b", "____", "a || b", "||||", "~~", "a `` b", "``code`",
		"__init", "**bold no close", "a **", "[](https://example.com)",
	} {
		plain, entities := ParseMarkdown(text)
		if plain != text || len(entities) != 0 {
			t.Errorf("ParseMarkdown(%q) = %q with %v, want the text alone", text, plain, entities)
		}
	}
}

func TestParseMarkdown_UnpairedMarkerLeavesLaterMarkupAlone(t *testing.T) {
	cases := []struct {
		input, plain string
		want         []string
	}{
		{"[a **b](https://example.com) c**", "a **b c**", []string{"url[a **b]https://example.com"}},
		{"a ** b *c*", "a ** b c", []string{"italic[c]"}},
		{"a `` b `c`", "a `` b c", []string{"code[c]"}},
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

// Telegram rejects an entity of length zero, so none may leave the parser
// whatever the input: later passes can also empty a span that held text.
func TestParseMarkdown_RandomMarkupNeverYieldsAnEmptyEntity(t *testing.T) {
	tokens := []string{
		"*", "**", "_", "__", "~~", "||", "`", "```", "```\n\n```", "```\nx\n```", "~~~\n~~~",
		"[", "]", "](", "![", "(", ")", "<", ">", "\n> ", "\n>", "> ", "\n", "\n\n    ", " ", `\`,
		"a", robot, "https://example.com", "tg://emoji?id=5", "<https://example.com>", emojiMarkup(robot, "7"), "[](u)",
	}

	rng := rand.New(rand.NewPCG(3, 4))

	for range 200000 {
		var source strings.Builder

		for range 1 + rng.IntN(12) {
			source.WriteString(tokens[rng.IntN(len(tokens))])
		}

		plain, entities := ParseMarkdown(source.String())
		units := len(utf16.Encode([]rune(plain)))

		for _, ent := range entities {
			if ent.GetLength() <= 0 || ent.GetOffset() < 0 || ent.GetOffset()+ent.GetLength() > units {
				t.Fatalf("%q -> %q: entity %+v is empty or outside the text", source.String(), plain, ent)
			}
		}
	}
}

// Once a marker between them is gone, stray bytes can join into a character,
// even into the one that stands for a code block.
func TestMarkdown_BrokenUTF8DoesNotPanic(t *testing.T) {
	check := func(text string) {
		defer func() {
			if cause := recover(); cause != nil {
				t.Fatalf("%q: %v", text, cause)
			}
		}()

		ParseMarkdown(text)
		LooksLikeMarkdown(text)

		_ = ValidateMarkdown(text)
	}

	for _, text := range []string{
		"__\xe2\x99__\x9f",                // two parts of one character
		"\x99",                            // a continuation byte alone
		"**a\xf0\x9f\x99",                 // cut short at the end
		"\xed\xa0\x80",                    // half of a surrogate pair
		"\xef\ufdd1\xb7\x90",              // a code block's placeholder, in parts
		"```\na\n```\xef\ufdd1\xb7\x90 b", // the same behind a code block
	} {
		check(text)
	}

	tokens := []string{
		"**", "__", "_", "*", "`", "||", "\\", "[", "](u)", "> ", "\n", "    ", "```", "a", string(preHolder), string(bulletHolder),
		"\xe2\x99", "\x9f", "\xf0\x9f", "\xed\xa0\x80", "\xef", "\xef\xb7", "\xb7\x90", "\x90",
	}

	rng := rand.New(rand.NewPCG(1, 2))

	for range 50_000 {
		var source strings.Builder

		for range 1 + rng.IntN(8) {
			source.WriteString(tokens[rng.IntN(len(tokens))])
		}

		check(source.String())
	}
}

func TestValidateMarkdown_RefusesACustomEmojiTargetOnALink(t *testing.T) {
	for _, text := range []string{
		`\` + emojiMarkup(robot, "5"),
		"[" + robot + "](tg://emoji?id=5)",
		"[a [b](tg://emoji?id=5)](https://example.com)",
		`[a \![b](tg://emoji?id=5)](https://example.com)`,
		"![" + robot + "](tg://emoji?x=1&id=5)",
		"[](tg://emoji?id=5)",
		`\![](tg://emoji?id=5)`,
	} {
		err := ValidateMarkdown(text)
		if !errors.Is(err, ErrCustomEmojiNotImage) {
			t.Errorf("ValidateMarkdown(%q) = %v, want ErrCustomEmojiNotImage", text, err)
		}

		_, entities := ParseMarkdown(text)
		if len(entities) != 0 {
			t.Errorf("ParseMarkdown(%q) = %v, want no entity", text, entities)
		}
	}

	literal := `!\[` + robot + "](tg://emoji?id=5)"

	err := ValidateMarkdown(literal)
	if err != nil {
		t.Errorf("ValidateMarkdown(%q) = %v, want nil", literal, err)
	}

	if plain, entities := ParseMarkdown(literal); plain != emojiMarkup(robot, "5") || len(entities) != 0 {
		t.Errorf("ParseMarkdown(%q) = %q with %v, want the markup as text", literal, plain, entities)
	}
}

// The conversion to Telegram entities drops an empty one whatever produced
// it, which would hide a parser that builds them again.
func TestParseMarkdown_EmptyMarkupYieldsNoRawEntity(t *testing.T) {
	for _, input := range []string{
		"2 ** 3", "a**b", "****", "**", "__", "____", "~~~~", "||||", "``code``", "**a** ** b",
		"[](https://example.com)", "a [](https://example.com/_b_) c", `[](https://example.com/\_b)`,
	} {
		_, entities := parseMarkdown(input)

		for _, ent := range entities {
			if ent.length <= 0 {
				t.Errorf("%q: raw entity %+v is empty", input, ent)
			}
		}
	}
}

func TestParseMarkdown_ALinkWithNoTextStaysAsWritten(t *testing.T) {
	const input = "a [](https://example.com/_b_) *c*"

	plain, entities := ParseMarkdown(input)
	if want := "a [](https://example.com/_b_) c"; plain != want {
		t.Errorf("plain = %q, want %q", plain, want)
	}

	if got, want := describeEntities(t, plain, entities), []string{"italic[c]"}; !slices.Equal(got, want) {
		t.Errorf("entities = %q, want %q", got, want)
	}
}

func TestParseMarkdown_ADoubledUnderscoreMayOpenAnItalic(t *testing.T) {
	for input, want := range map[string]string{"__a_": "_a", "__foo and bar_": "_foo and bar"} {
		plain, entities := ParseMarkdown(input)
		if plain != want {
			t.Errorf("%q: plain = %q, want %q", input, plain, want)
		}

		if got := describeEntities(t, plain, entities); !slices.Equal(got, []string{"italic[" + want[1:] + "]"}) {
			t.Errorf("%q: entities = %q, want the italic", input, got)
		}
	}
}

func TestValidateMarkdown_CapsTheSourceLength(t *testing.T) {
	// Characters, not bytes: the robot takes four.
	longest := strings.Repeat(robot, MaxMarkdownSource)

	err := ValidateMarkdown(longest)
	if err != nil {
		t.Errorf("a source of exactly the limit: ValidateMarkdown = %v, want nil", err)
	}

	err = ValidateMarkdown(longest + "a")
	if !errors.Is(err, ErrMarkdownTooLong) {
		t.Errorf("a source one over the limit: ValidateMarkdown = %v, want ErrMarkdownTooLong", err)
	}
}

// parseTime is the processor time of the best of up to three runs, which stops
// early once one is within the budget: only a slow input needs the noise removed.
func parseTime(t *testing.T, source string, budget time.Duration) time.Duration {
	t.Helper()

	var best time.Duration

	for run := range 3 {
		started := cpuTime(t)

		err := ValidateMarkdown(source)
		if errors.Is(err, ErrMarkdownTooLong) {
			t.Fatal("the source is over the cap and was not parsed")
		}

		if elapsed := cpuTime(t) - started; run == 0 || elapsed < best {
			best = elapsed
		}

		if best <= budget {
			break
		}
	}

	return best
}

// A run of open brackets is quadratic by itself. An input of the same
// length that takes many times longer rescans the text once more per
// bracket, and at the cap such a call blocks for many seconds.
func TestValidateMarkdown_NoRepeatedTargetIsCubic(t *testing.T) {
	const (
		length = MaxMarkdownSource / 3
		factor = 8
	)

	budget := factor * parseTime(t, strings.Repeat("[", length)+")", 0)
	tokens := []string{`\)`, `\(`, "(", ")", " ", "a", "!", "<", "`", "*", "tg://emoji?id="}

	for _, first := range tokens {
		for _, second := range tokens {
			unit := "](" + first + second
			count := length / (1 + len(unit))
			source := strings.Repeat("[", count) + strings.Repeat(unit, count) + ")"

			if elapsed := parseTime(t, source, budget); elapsed > budget {
				t.Errorf("%q repeated %d times took %v, budget %v", unit, count, elapsed, budget)
			}
		}
	}
}

func TestValidateMarkdown_IsNotCubicAtTheCap(t *testing.T) {
	const unit = `](\) `

	count := (MaxMarkdownSource - 1) / (1 + len(unit))
	source := strings.Repeat("[", count) + strings.Repeat(unit, count) + ")"

	if elapsed := parseTime(t, source, 10*time.Second); elapsed > 10*time.Second {
		t.Errorf("took %v", elapsed)
	}
}

// Unlike a link, an emoji lets the search for the closing bracket go on
// behind it, so every open bracket searches past every emoji.
func TestValidateMarkdown_UnbalancedEmojiTargetsAreNotCubic(t *testing.T) {
	const (
		length = MaxMarkdownSource / 2
		factor = 8
	)

	budget := factor * parseTime(t, strings.Repeat("[", length)+")", 0)

	for _, unit := range []string{"![](tg://emoji?id=()", "![](tg://emoji?id=5)", "](```\nx\n```"} {
		count := length / (1 + len(unit))
		source := strings.Repeat("[", count) + strings.Repeat(unit, count) + ")"

		if elapsed := parseTime(t, source, budget); elapsed > budget {
			t.Errorf("%q repeated %d times took %v, budget %v", unit, count, elapsed, budget)
		}
	}
}

// Eight times the cap, which ParseMarkdown does not enforce, sets the times far
// apart: a parser that measures the run again for each of its markers is many
// times over the budget, this one far below it.
func TestParseMarkdown_ARunOfMarkersInALinkTextIsReadOnce(t *testing.T) {
	const budget = 5 * time.Second

	started := cpuTime(t)

	ParseMarkdown("[a" + strings.Repeat("*", 8*MaxMarkdownSource) + "(](u)")

	if elapsed := cpuTime(t) - started; elapsed > budget {
		t.Errorf("took %v, budget %v", elapsed, budget)
	}
}

// The cap must leave room for the markup of a message that uses all of
// Telegram's own limit.
func TestMaxMarkdownSource_LeavesRoomForMarkup(t *testing.T) {
	if MaxMarkdownSource < 2*messageLengthFastPath {
		t.Errorf("MaxMarkdownSource = %d, too close to the message limit %d", MaxMarkdownSource, messageLengthFastPath)
	}
}

// Sources that are slow, or were with an earlier parser. One that reads on
// from the same place more than once can take minutes on them.
// The budget is processor time, so that a busy machine does not use it up, and
// far above what they take, to leave room for the race detector.
func TestValidateMarkdown_HostileSourcesAtTheCap(t *testing.T) {
	const budget = 20 * time.Second

	// repeated gives every unit an equal share of the cap.
	repeated := func(tail string, units ...string) string {
		source := ""
		for _, unit := range units {
			source += strings.Repeat(unit, (MaxMarkdownSource-len(tail))/len(units)/len(unit))
		}

		return source + tail
	}

	// nested puts one long target behind as many brackets.
	nested := func(start, unit string) string {
		half := MaxMarkdownSource/2 - len("](a://)")

		return strings.Repeat("[", half) + "](" + start + strings.Repeat(unit, half/len(unit)) + ")"
	}

	// Each of these markers has no pair, so each searches to the end.
	const unpaired = "**a ~~a __a *a _a "

	nestedMarkers := func(source string) string {
		return unpaired[:len(unpaired)-2] + source + " a* a__ a~~ a**"
	}

	half := strings.Repeat("[", (MaxMarkdownSource-len(unpaired))/2-1)

	backticks := ""
	for run := 125; run > 0; run-- {
		backticks += strings.Repeat("`", run) + "a"
	}

	for name, source := range map[string]string{
		"targets cut by a line break":         repeated("\n)", "[", "[", "]("),
		"angle targets cut by a line break":   repeated("\n)", "[", "[", "](<"),
		"bold in links to an emoji":           repeated("", "[**](tg://emoji?", "[)"),
		"bold before brackets in autolinks":   repeated("", "[**!](tg://emoji?id=5", "<[)"),
		"links around an emoji":               repeated("", "**![", ")](tg://emoji?id=5", "["),
		"italic in links to an emoji":         repeated("", "[_](tg://emoji?id=5)", "]"),
		"links to an emoji inside each other": repeated("", "](tg://emoji?id=5)>[_", "](tg://emoji?[*", "**![[)"),
		"escaped parentheses in a URL":        nested("a://", `\)`),
		"unpaired quotes in a target":         nested("", ` "`),
		"quotes before a blank tail": strings.Repeat("[](tg://emoji?", 390) + strings.Repeat(" '", 2730) +
			"y" + strings.Repeat(" ", 5458) + ")||||",
		"runs of backticks of every length":   half + backticks + ")",
		"unpaired markers and backticks":      unpaired + half + backticks + ")",
		"unpaired markers and open brackets":  unpaired + half + half + ")",
		"unpaired markers and angle brackets": unpaired + half + strings.Repeat("<", len(half)) + ")",
		"nested markers and open targets":     nestedMarkers(repeated("\n)", "[", "](<")[len(unpaired)*4:]),
		"nested markers and angle brackets":   nestedMarkers(half + strings.Repeat("<", len(half)-len(unpaired)) + ")"),
		"brackets behind a cut target":        "[](" + half + strings.Repeat("<", len(half)) + "\n)",
		"emoji behind a cut target":           "[](" + half + strings.Repeat("🙂", len(half)) + "\n)",
		"emoji behind many cut targets":       strings.Repeat("[](", 2700) + strings.Repeat("🙂", 8200) + "\n)",
		"quotes and targets between brackets": "* *" + half[:len(half)-10] + `<** "](<<** "](<` + strings.Repeat("<", len(half)) + "\n)",
		"spoiler behind a cut target":         "[](" + half + strings.Repeat("<", len(half)-len("||x||")) + "\n)||x||",
		"spoiler around open targets":         "||" + repeated("\n)||", "[", "](")[len(`[[`):],
		"spoiler markers in inline code":      repeated("", "`||`"),
		"spoilers one after the other":        repeated("", "||a|| "),
		"spoilers and one loose marker":       repeated("|| b", "||a|| "),
		"loose spoiler markers":               repeated("", "|| a "),
		"spoilers around unpaired markers":    repeated("", "||*_a|| "),
		"spoilers and open brackets":          repeated("", "||[a|| "),
		"spoiler markers and backticks":       repeated("", "||a`|| "),
		"unpaired markers and open targets":   unpaired + repeated("\n)", "[", "](")[len(unpaired)*2:],
	} {
		passed := t.Run(name, func(t *testing.T) {
			length := utf8.RuneCountInString(source)
			if length > MaxMarkdownSource {
				t.Fatalf("%d characters are over the cap and would not be parsed", length)
			}

			done := make(chan struct{})
			started := cpuTime(t)

			go func() {
				defer close(done)

				_ = ValidateMarkdown(source)
			}()

			tick := time.NewTicker(100 * time.Millisecond)
			defer tick.Stop()

			for {
				select {
				case <-done:
					t.Logf("%d characters took %v", length, cpuTime(t)-started)

					return
				case <-tick.C:
					if used := cpuTime(t) - started; used > budget {
						t.Fatalf("%d characters took more than %v", length, budget)
					}
				}
			}
		})
		if !passed {
			t.Fatal("the source above failed and may still be being parsed, so no other one can be timed")
		}
	}
}
