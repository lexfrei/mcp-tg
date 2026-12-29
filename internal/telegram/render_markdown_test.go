package telegram_test

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
)

func entity(kind string, offset, length int) telegram.Entity {
	return telegram.Entity{Type: kind, Offset: offset, Length: length}
}

func TestRenderMarkdown(t *testing.T) {
	const (
		bold    = telegram.EntityTypeBold
		italic  = telegram.EntityTypeItalic
		under   = telegram.EntityTypeUnderline
		spoiler = telegram.EntityTypeSpoiler
		code    = telegram.EntityTypeCode
		pre     = telegram.EntityTypePre
		quote   = telegram.EntityTypeBlockquote
	)

	link := func(offset, length int, url string) telegram.Entity {
		return telegram.Entity{Type: telegram.EntityTypeTextURL, Offset: offset, Length: length, URL: url}
	}

	for name, test := range map[string]struct {
		text     string
		entities []telegram.Entity
		want     string
	}{
		"plain":                      {"hello", nil, "hello"},
		"empty":                      {"", nil, ""},
		"markers in the text":        {`2 * 3, a__b, x || y ~~ \ [1] <u>`, nil, `2 \* 3, a\_\_b, x \|\| y \~\~ \\ \[1\] \<u>`},
		"quote-like and list lines":  {"> a\n* b\n- c > d", nil, "\\> a\n\\* b\n- c > d"},
		"indented line":              {"a\n\n    b", nil, "a\n\n\\    b"},
		"indented line in a text":    {"a\n    b", nil, "a\n    b"},
		"bold":                       {"a b c", []telegram.Entity{entity(bold, 2, 1)}, "a **b** c"},
		"offsets are UTF-16":         {"🙂 b", []telegram.Entity{entity(bold, 3, 1)}, "🙂 **b**"},
		"italic in a word":           {"abc", []telegram.Entity{entity(italic, 1, 1)}, "a*b*c"},
		"bold and italic":            {"x", []telegram.Entity{entity(bold, 0, 1), entity(italic, 0, 1)}, "**_x_**"},
		"italic at the end of bold":  {"a b", []telegram.Entity{entity(bold, 0, 3), entity(italic, 2, 1)}, "**a _b_**"},
		"underline and italic":       {"x", []telegram.Entity{entity(under, 0, 1), entity(italic, 0, 1)}, "__*x*__"},
		"underline before a word":    {"ab", []telegram.Entity{entity(under, 0, 1)}, `__a__\b`},
		"italic with a space":        {" a", []telegram.Entity{entity(italic, 0, 2)}, "_ a_"},
		"spoiler with bars":          {"|a|", []telegram.Entity{entity(spoiler, 0, 3)}, `||\|a\|||`},
		"code":                       {`a*b`, []telegram.Entity{entity(code, 0, 3)}, "`a*b`"},
		"code with a backtick":       {"`a", []telegram.Entity{entity(code, 0, 2)}, "`` `a ``"},
		"code ending in a backslash": {`a\`, []telegram.Entity{entity(code, 0, 2)}, "``a\\``"},
		"code beside a spoiler":      {"a`b c", []telegram.Entity{entity(code, 0, 3), entity(spoiler, 4, 1)}, "``a`b`` ||c||"},
		"code between two spoilers": {
			"probe c tail",
			[]telegram.Entity{entity(spoiler, 0, 5), entity(code, 6, 1), entity(spoiler, 8, 4)},
			"||probe|| `c` ||tail||",
		},
		"block":                      {"a\nb", []telegram.Entity{{Type: pre, Length: 3, Language: "go"}}, "```go\na\nb\n```"},
		"block with a fence":         {"```", []telegram.Entity{entity(pre, 0, 3)}, "````\n```\n````"},
		"block behind a list marker": {"-  x", []telegram.Entity{entity(pre, 2, 2)}, "\\- ```\n x\n```"},
		"quote":                      {"a\nb\nc", []telegram.Entity{entity(quote, 0, 3)}, "> a\n> b\nc"},
		"block in a quote":           {"a\nb", []telegram.Entity{entity(quote, 0, 3), entity(pre, 0, 3)}, "> ```\n> a\n> b\n> ```"},
		"link": {
			"a [b]", []telegram.Entity{link(0, 5, "https://example.com/x_(y)")}, `[a \[b\]](https://example.com/x_(y))`,
		},
		"link with a lone parenthesis": {
			"a", []telegram.Entity{link(0, 1, "https://example.com/x)")}, "[a](<https://example.com/x)>)",
		},
		"link with a lone parenthesis beside a spoiler": {
			"a c", []telegram.Entity{link(0, 1, "https://example.com/x)"), entity(spoiler, 2, 1)}, "[a](<https://example.com/x)>) ||c||",
		},
		"bold link": {"a", []telegram.Entity{link(0, 1, "tg://user?id=1"), entity(bold, 0, 1)}, "**[a](tg://user?id=1)**"},
		"underscore in the target of a bold italic link": {
			"a",
			[]telegram.Entity{link(0, 1, "https://example.com/x_y"), entity(bold, 0, 1), entity(italic, 0, 1)},
			"**_[a](https://example.com/x_y)_**",
		},
		"quote with its line break": {"a\nb", []telegram.Entity{entity(quote, 0, 2)}, "> a\\\nb"},
		"italic up to a line break": {"a\n", []telegram.Entity{entity(italic, 0, 2)}, "_a\n_"},
		"italics side by side":      {"ab", []telegram.Entity{entity(italic, 0, 1), entity(italic, 1, 1)}, "*a*_b_"},
		"links side by side":        {"ab", []telegram.Entity{link(0, 1, "u"), link(1, 1, "v")}, "[a](u)[b](v)"},
		"blocks side by side":       {"ab", []telegram.Entity{entity(pre, 0, 1), entity(pre, 1, 1)}, "```\na\n```~~~\nb\n~~~"},
		"bold out of a quote":       {"a\nb", []telegram.Entity{entity(quote, 0, 1), entity(bold, 0, 3)}, "> **a\nb**"},
		"custom emoji": {
			"🙂", []telegram.Entity{{Type: telegram.EntityTypeCustomEmoji, Length: 2, CustomEmojiID: "5"}}, "![🙂](tg://emoji?id=5)",
		},
		"keycap emoji": {
			"*️⃣", []telegram.Entity{{Type: telegram.EntityTypeCustomEmoji, Length: 3, CustomEmojiID: "5"}}, `![\*️⃣](tg://emoji?id=5)`,
		},
		"found by Telegram itself": {
			"see https://example.com/a_b #c @d",
			[]telegram.Entity{entity(telegram.EntityTypeURL, 4, 23), entity(telegram.EntityTypeHashtag, 28, 2)},
			`see https://example.com/a\_b #c @d`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, ok := telegram.RenderMarkdown(test.text, test.entities)
			if !ok || got != test.want {
				t.Errorf("RenderMarkdown() = %q, %v, want %q", got, ok, test.want)
			}
		})
	}
}

func TestRenderMarkdown_RefusesWhatTheDialectCannotExpress(t *testing.T) {
	const (
		bold   = telegram.EntityTypeBold
		italic = telegram.EntityTypeItalic
		code   = telegram.EntityTypeCode
		link   = telegram.EntityTypeTextURL
		emoji  = telegram.EntityTypeCustomEmoji
	)

	for name, test := range map[string]struct {
		text     string
		entities []telegram.Entity
	}{
		"a kind the renderer does not know": {"abc", []telegram.Entity{entity("made_up", 0, 3)}},
		"date":                              {"now", []telegram.Entity{{Type: telegram.EntityTypeDateTime, Length: 3, UnixTime: 1}}},
		"mention by ID":                     {"Bob", []telegram.Entity{{Type: telegram.EntityTypeMentionName, Length: 3, UserID: 1}}},
		"overlap":                           {"abc", []telegram.Entity{entity(bold, 0, 2), entity(italic, 1, 2)}},
		"bold inside code":                  {"abc", []telegram.Entity{entity(code, 0, 3), entity(bold, 1, 1)}},
		"code inside a link":                {"a", []telegram.Entity{{Type: link, Length: 1, URL: "https://example.com"}, entity(code, 0, 1)}},
		"emoji inside a link": {"🙂", []telegram.Entity{
			{Type: link, Length: 2, URL: "https://example.com"}, {Type: emoji, Length: 2, CustomEmojiID: "5"},
		}},
		"emoji on a letter":         {"a", []telegram.Entity{{Type: emoji, Length: 1, CustomEmojiID: "5"}}},
		"emoji with a bad ID":       {"🙂", []telegram.Entity{{Type: emoji, Length: 2, CustomEmojiID: "x"}}},
		"link to an e-mail address": {"a", []telegram.Entity{{Type: link, Length: 1, URL: "a@example.com"}}},
		"link with mailto":          {"a", []telegram.Entity{{Type: link, Length: 1, URL: "mailto:a@example.com"}}},
		"code inside a spoiler":     {"abc", []telegram.Entity{entity(telegram.EntityTypeSpoiler, 0, 3), entity(code, 1, 1)}},
		"blanks inside two spoilers": {
			"probe c tail",
			[]telegram.Entity{entity(telegram.EntityTypeSpoiler, 0, 6), entity(code, 6, 1), entity(telegram.EntityTypeSpoiler, 7, 5)},
		},
		"code next to code":   {"ab", []telegram.Entity{entity(code, 0, 1), entity(code, 1, 1)}},
		"bold next to bold":   {"ab", []telegram.Entity{entity(bold, 0, 1), entity(bold, 1, 1)}},
		"quote inside a line": {"abc", []telegram.Entity{entity(telegram.EntityTypeBlockquote, 1, 1)}},
		"quotes on consecutive lines": {"a\nb", []telegram.Entity{
			entity(telegram.EntityTypeBlockquote, 0, 1), entity(telegram.EntityTypeBlockquote, 2, 1),
		}},
		"underline from inside a word":   {"abc", []telegram.Entity{entity(telegram.EntityTypeUnderline, 1, 2)}},
		"beyond the text":                {"a", []telegram.Entity{entity(bold, 0, 2)}},
		"half of a surrogate pair":       {"🙂", []telegram.Entity{entity(bold, 0, 1)}},
		"too many entities":              {strings.Repeat("a ", 201), manyBold(201)},
		"longer than the parser accepts": {strings.Repeat("a", telegram.MaxMarkdownSource+1), nil},
	} {
		t.Run(name, func(t *testing.T) {
			if got, ok := telegram.RenderMarkdown(test.text, test.entities); ok || got != "" {
				t.Errorf("RenderMarkdown() = %q, %v, want nothing", got, ok)
			}
		})
	}
}

func manyBold(count int) []telegram.Entity {
	entities := make([]telegram.Entity, count)
	for idx := range entities {
		entities[idx] = entity(telegram.EntityTypeBold, 2*idx, 1)
	}

	return entities
}

// markdownPieces are glued into random sources: every marker of the dialect,
// what surrounds markers in real texts, and characters outside the BMP.
func markdownPieces() []string {
	return []string{
		"**", "**", "__", "__", "~~", "||", "||", "*", "*", "_", "_", "`", "`", "``", "```", "```\n", "\n```\n", "~~~",
		"[", "](https://example.com)", "](u_(v)*)", "](a@example.com)", "![🙂](tg://emoji?id=5)", "<https://example.com/a_b>",
		"a", "b", "word", "имя", "1", " ", " ", " ", "\n", "\n", "\n\n", "\n> ", "\n- ", "\n* ", "\n1. ", "\n    ", "> ",
		"\\", "🙂", "|", "!", "(", ")", "]", "<", ">", ".", "secret",
	}
}

func glued(random *rand.Rand, pieces []string, most int) string {
	var source strings.Builder
	for range random.IntN(most) + 1 {
		source.WriteString(pieces[random.IntN(len(pieces))])
	}

	return source.String()
}

// sorted puts formatting into an order that does not depend on the parser's.
func sorted(entities []telegram.Entity) []string {
	keys := make([]string, 0, len(entities))

	for _, ent := range entities {
		if telegram.IsFormattingEntity(ent.Type) {
			keys = append(keys, fmt.Sprintf("%+v", ent))
		}
	}

	slices.Sort(keys)

	return keys
}

// checkRoundTrip renders a message and reports whether it could be, after
// checking that what was rendered sends the same message again.
func checkRoundTrip(t *testing.T, text string, entities []telegram.Entity) bool {
	t.Helper()

	source, ok := telegram.RenderMarkdown(text, entities)
	if !ok {
		return false
	}

	err := telegram.ValidateMarkdown(source)
	if err != nil {
		t.Fatalf("%q %+v rendered as %q, which is refused: %v", text, entities, source, err)
	}

	plain, raw := telegram.ParseMarkdown(source)
	parsed := telegram.ConvertEntities(raw)

	if plain != text || !slices.Equal(sorted(parsed), sorted(entities)) {
		t.Fatalf("%q %+v rendered as %q, which parses to %q %+v", text, entities, source, plain, parsed)
	}

	return true
}

func TestRenderMarkdown_RoundTripsWhatTheParserProduces(t *testing.T) {
	const total = 30000

	random := rand.New(rand.NewPCG(1, 2))
	rendered := 0

	for range total {
		text, raw := telegram.ParseMarkdown(glued(random, markdownPieces(), 16))
		if checkRoundTrip(t, text, telegram.ConvertEntities(raw)) {
			rendered++
		}
	}

	t.Logf("rendered %d of %d", rendered, total)

	if rendered < total*9/10 {
		t.Errorf("rendered only %d of %d", rendered, total)
	}
}

func TestRenderMarkdown_AllowsManyEntities(t *testing.T) {
	if !checkRoundTrip(t, strings.Repeat("a ", 200), manyBold(200)) {
		t.Error("not rendered")
	}
}

func TestRenderMarkdown_KeepsAnyTextWithoutFormatting(t *testing.T) {
	random := rand.New(rand.NewPCG(3, 4))

	for range 30000 {
		text := glued(random, markdownPieces(), 16)
		if !checkRoundTrip(t, text, nil) {
			t.Fatalf("%q was not rendered", text)
		}
	}
}

func randomEntities(random *rand.Rand, text string) []telegram.Entity {
	kinds := []string{
		telegram.EntityTypeBold, telegram.EntityTypeItalic, telegram.EntityTypeUnderline, telegram.EntityTypeStrike,
		telegram.EntityTypeSpoiler, telegram.EntityTypeCode, telegram.EntityTypePre, telegram.EntityTypeBlockquote,
		telegram.EntityTypeTextURL, telegram.EntityTypeCustomEmoji, telegram.EntityTypeMentionName, telegram.EntityTypeURL,
	}
	length := len(utf16.Encode([]rune(text)))
	entities := make([]telegram.Entity, random.IntN(4)+1)

	for idx := range entities {
		start := random.IntN(length)
		entities[idx] = entity(kinds[random.IntN(len(kinds))], start, random.IntN(length-start)+1)

		switch entities[idx].Type {
		case telegram.EntityTypeTextURL:
			entities[idx].URL = []string{"https://example.com/a_b", "u||v", "x)(", `C:\(`}[random.IntN(4)]
		case telegram.EntityTypeCustomEmoji:
			entities[idx].CustomEmojiID = "5"
		}
	}

	return entities
}

func TestRenderMarkdown_NeverWrongOnAnyEntities(t *testing.T) {
	random := rand.New(rand.NewPCG(5, 6))

	for range 30000 {
		text := glued(random, markdownPieces(), 8)
		checkRoundTrip(t, text, randomEntities(random, text))
	}
}

// The text of a spoiler must stay hidden when the source is sent.
func TestRenderMarkdown_KeepsASpoilerHidden(t *testing.T) {
	const secret = "SECRET"

	random := rand.New(rand.NewPCG(7, 8))
	rendered := 0

	for range 20000 {
		before, after := glued(random, markdownPieces(), 6), glued(random, markdownPieces(), 6)
		text := before + secret + after
		start := len(utf16.Encode([]rune(before)))
		entities := append(randomEntities(random, text), entity(telegram.EntityTypeSpoiler, start, len(secret)))

		source, ok := telegram.RenderMarkdown(text, entities)
		if !ok {
			continue
		}

		rendered++

		plain, raw := telegram.ParseMarkdown(source)
		hidden := slices.ContainsFunc(telegram.ConvertEntities(raw), func(ent telegram.Entity) bool {
			return ent.Type == telegram.EntityTypeSpoiler && ent.Offset <= start && ent.Offset+ent.Length >= start+len(secret)
		})

		if plain != text || !hidden {
			t.Fatalf("%q sends the text of the spoiler in the open: %q", source, plain)
		}
	}

	if rendered < 1000 {
		t.Errorf("only %d messages with a spoiler were rendered", rendered)
	}
}
