package telegram

import (
	"errors"
	"strings"
	"testing"

	"github.com/gotd/td/tg"
)

const (
	robot  = "\U0001F916" // two UTF-16 code units
	star   = "\u2B50"     // one
	mascot = "5384247740446315685"
)

// mascotID is the document id mascot spells. It needs 63 bits, so it also
// covers an id no float64 could carry.
const mascotID int64 = 5384247740446315685

func emojiMarkup(alt, id string) string {
	return "![" + alt + "](tg://emoji?id=" + id + ")"
}

// customEmojis returns every custom emoji entity in the slice, in order.
func customEmojis(ents []tg.MessageEntityClass) []*tg.MessageEntityCustomEmoji {
	var out []*tg.MessageEntityCustomEmoji

	for _, ent := range ents {
		if emoji, ok := ent.(*tg.MessageEntityCustomEmoji); ok {
			out = append(out, emoji)
		}
	}

	return out
}

// assertEmoji fails unless the entity carries id and covers exactly alt.
func assertEmoji(t *testing.T, plain string, ent *tg.MessageEntityCustomEmoji, alt string, id int64) {
	t.Helper()

	if ent.DocumentID != id {
		t.Errorf("DocumentID = %d, want %d", ent.DocumentID, id)
	}

	if got := preSlice(plain, ent.Offset, ent.Length); got != alt {
		t.Errorf("entity at offset=%d length=%d covers %q, want %q (plain %q)",
			ent.Offset, ent.Length, got, alt, plain)
	}
}

func TestParseMarkdown_CustomEmoji_Positions(t *testing.T) {
	cases := []struct {
		name, input, plain string
		offset             int
	}{
		{"alone", emojiMarkup(robot, mascot), robot, 0},
		{"at the start", emojiMarkup(robot, mascot) + " hello", robot + " hello", 0},
		{"in the middle", "hi " + emojiMarkup(robot, mascot) + " there", "hi " + robot + " there", 3},
		{"at the end", "done " + emojiMarkup(robot, mascot), "done " + robot, 5},
		{"after an astral rune", robot + " " + emojiMarkup(robot, mascot), robot + " " + robot, 3},
		{"glued to a word", "ok" + emojiMarkup(robot, mascot) + "!", "ok" + robot + "!", 2},
		{"on a second line", "one\n" + emojiMarkup(robot, mascot), "one\n" + robot, 4},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			plain, entities := ParseMarkdown(test.input)
			if plain != test.plain {
				t.Fatalf("plain = %q, want %q", plain, test.plain)
			}

			if len(entities) != 1 {
				t.Fatalf("got %d entities, want 1: %v", len(entities), entities)
			}

			emojis := customEmojis(entities)
			if len(emojis) != 1 {
				t.Fatalf("got %T, want a custom emoji", entities[0])
			}

			if emojis[0].Offset != test.offset || emojis[0].Length != 2 {
				t.Errorf("offset=%d length=%d, want offset=%d length=2",
					emojis[0].Offset, emojis[0].Length, test.offset)
			}

			assertEmoji(t, plain, emojis[0], robot, mascotID)
		})
	}
}

// The placeholder is sent as written, whatever its width: a BMP emoji is
// one UTF-16 unit, a flag is four, and the entity has to cover all of it.
func TestParseMarkdown_CustomEmoji_PlaceholderWidth(t *testing.T) {
	flag := "\U0001F1E8\U0001F1FF"

	for _, alt := range []string{star, robot, flag} {
		plain, entities := ParseMarkdown("a " + emojiMarkup(alt, "42") + " b")
		if plain != "a "+alt+" b" {
			t.Fatalf("plain = %q", plain)
		}

		emojis := customEmojis(entities)
		if len(emojis) != 1 {
			t.Fatalf("alt %q: got %d custom emoji, want 1", alt, len(emojis))
		}

		assertEmoji(t, plain, emojis[0], alt, 42)
	}
}

func TestParseMarkdown_CustomEmoji_EmptyPlaceholderGetsTheDefault(t *testing.T) {
	plain, entities := ParseMarkdown("hi " + emojiMarkup("", mascot))
	if plain != "hi "+defaultCustomEmojiAlt {
		t.Fatalf("plain = %q, want the default placeholder", plain)
	}

	emojis := customEmojis(entities)
	if len(emojis) != 1 {
		t.Fatalf("got %d custom emoji, want 1", len(emojis))
	}

	// Telegram rejects a zero-length entity, which is what an empty
	// placeholder would otherwise produce.
	assertEmoji(t, plain, emojis[0], defaultCustomEmojiAlt, mascotID)
}

func TestParseMarkdown_CustomEmoji_SeveralInARow(t *testing.T) {
	input := emojiMarkup(robot, "1") + emojiMarkup(star, "2") + emojiMarkup(robot, "3") + " " + emojiMarkup(robot, "4")

	plain, entities := ParseMarkdown(input)
	if plain != robot+star+robot+" "+robot {
		t.Fatalf("plain = %q", plain)
	}

	emojis := customEmojis(entities)
	if len(emojis) != 4 || len(entities) != 4 {
		t.Fatalf("got %d custom emoji of %d entities, want 4 of 4", len(emojis), len(entities))
	}

	wantOffsets := []int{0, 2, 3, 6}
	wantAlts := []string{robot, star, robot, robot}

	for idx, emoji := range emojis {
		if emoji.Offset != wantOffsets[idx] {
			t.Errorf("emoji %d: offset = %d, want %d", idx, emoji.Offset, wantOffsets[idx])
		}

		assertEmoji(t, plain, emoji, wantAlts[idx], int64(idx+1))
	}
}

func TestParseMarkdown_CustomEmoji_NextToOtherMarkup(t *testing.T) {
	input := "**bold** " + emojiMarkup(robot, mascot) + " `code` [link](https://example.com) " +
		emojiMarkup(robot, "7") + " *it*"

	plain, entities := ParseMarkdown(input)
	if want := "bold " + robot + " code link " + robot + " it"; plain != want {
		t.Fatalf("plain = %q, want %q", plain, want)
	}

	if len(entities) != 6 {
		t.Fatalf("got %d entities, want 6: %v", len(entities), entities)
	}

	emojis := customEmojis(entities)
	if len(emojis) != 2 {
		t.Fatalf("got %d custom emoji, want 2", len(emojis))
	}

	assertEmoji(t, plain, emojis[0], robot, mascotID)
	assertEmoji(t, plain, emojis[1], robot, 7)

	for _, ent := range entities {
		switch typed := ent.(type) {
		case *tg.MessageEntityCode:
			if got := preSlice(plain, typed.Offset, typed.Length); got != "code" {
				t.Errorf("code covers %q", got)
			}
		case *tg.MessageEntityTextURL:
			if got := preSlice(plain, typed.Offset, typed.Length); got != "link" || typed.URL != "https://example.com" {
				t.Errorf("link covers %q -> %q", got, typed.URL)
			}
		case *tg.MessageEntityItalic:
			if got := preSlice(plain, typed.Offset, typed.Length); got != "it" {
				t.Errorf("italic covers %q", got)
			}
		}
	}
}

func TestParseMarkdown_CustomEmoji_InsideEmphasis(t *testing.T) {
	plain, entities := ParseMarkdown("x **go " + emojiMarkup(robot, mascot) + " now** y")
	if want := "x go " + robot + " now y"; plain != want {
		t.Fatalf("plain = %q, want %q", plain, want)
	}

	emojis := customEmojis(entities)
	if len(emojis) != 1 || len(entities) != 2 {
		t.Fatalf("got %d custom emoji of %d entities, want 1 of 2", len(emojis), len(entities))
	}

	assertEmoji(t, plain, emojis[0], robot, mascotID)

	for _, ent := range entities {
		if bold, ok := ent.(*tg.MessageEntityBold); ok {
			if got := preSlice(plain, bold.Offset, bold.Length); got != "go "+robot+" now" {
				t.Errorf("bold covers %q", got)
			}
		}
	}
}

func TestParseMarkdown_CustomEmoji_InsideBlockquote(t *testing.T) {
	plain, entities := ParseMarkdown("> quoted " + emojiMarkup(robot, mascot) + "\nafter " + emojiMarkup(robot, "9"))
	if want := "quoted " + robot + "\nafter " + robot; plain != want {
		t.Fatalf("plain = %q, want %q", plain, want)
	}

	emojis := customEmojis(entities)
	if len(emojis) != 2 {
		t.Fatalf("got %d custom emoji, want 2", len(emojis))
	}

	assertEmoji(t, plain, emojis[0], robot, mascotID)
	assertEmoji(t, plain, emojis[1], robot, 9)
}

// Escape removal used to map offsets by rune while entities count UTF-16
// units, so an escape AFTER an astral rune moved every later entity one
// unit off. A custom emoji placeholder is an astral rune almost every
// time, which turns that corner into the common case.
func TestParseMarkdown_CustomEmoji_EscapesAroundIt(t *testing.T) {
	input := `a\*b ` + emojiMarkup(robot, mascot) + ` c\_d ` + emojiMarkup(robot, "5") + ` **e\*f**`

	plain, entities := ParseMarkdown(input)
	if want := "a*b " + robot + " c_d " + robot + " e*f"; plain != want {
		t.Fatalf("plain = %q, want %q", plain, want)
	}

	emojis := customEmojis(entities)
	if len(emojis) != 2 {
		t.Fatalf("got %d custom emoji, want 2", len(emojis))
	}

	assertEmoji(t, plain, emojis[0], robot, mascotID)
	assertEmoji(t, plain, emojis[1], robot, 5)

	for _, ent := range entities {
		if bold, ok := ent.(*tg.MessageEntityBold); ok {
			if got := preSlice(plain, bold.Offset, bold.Length); got != "e*f" {
				t.Errorf("bold covers %q, want %q", got, "e*f")
			}
		}
	}
}

func TestParseMarkdown_CustomEmoji_FencedBlockBeforeIt(t *testing.T) {
	plain, entities := ParseMarkdown("```\nx := 1\n```\n" + emojiMarkup(robot, mascot) + " ok")

	emojis := customEmojis(entities)
	if len(emojis) != 1 {
		t.Fatalf("got %d custom emoji, want 1", len(emojis))
	}

	assertEmoji(t, plain, emojis[0], robot, mascotID)
}

// Inside code nothing is markup, and the spelling has to survive there
// for anyone documenting it.
func TestParseMarkdown_CustomEmoji_LiteralInsideCode(t *testing.T) {
	markup := emojiMarkup(robot, mascot)

	for _, input := range []string{"`" + markup + "`", "```\n" + markup + "\n```"} {
		plain, entities := ParseMarkdown(input)
		if plain != markup {
			t.Errorf("plain = %q, want the markup verbatim", plain)
		}

		if len(customEmojis(entities)) != 0 {
			t.Errorf("%q produced a custom emoji inside code", input)
		}
	}
}

func TestParseMarkdown_CustomEmoji_EscapedBangStaysLiteral(t *testing.T) {
	_, entities := ParseMarkdown(`\` + emojiMarkup(robot, mascot))
	if len(customEmojis(entities)) != 0 {
		t.Error("an escaped ! still produced a custom emoji")
	}
}

// An image with any other target is not ours: the parser has no image
// syntax and keeps treating it as "!" followed by a link.
func TestParseMarkdown_ImageWithAnotherTargetIsUntouched(t *testing.T) {
	plain, entities := ParseMarkdown("![pic](https://example.com/a.png)")
	if plain != "!pic" {
		t.Fatalf("plain = %q, want %q", plain, "!pic")
	}

	if len(entities) != 1 {
		t.Fatalf("got %d entities, want 1", len(entities))
	}

	if _, ok := entities[0].(*tg.MessageEntityTextURL); !ok {
		t.Errorf("got %T, want a text_url", entities[0])
	}
}

func invalidEmojiIDs() map[string]string {
	return map[string]string{
		"empty":           "",
		"letters":         "abc",
		"mixed":           "123abc",
		"negative":        "-5",
		"signed":          "+5",
		"zero":            "0",
		"decimal point":   "1.5",
		"over int64":      "9223372036854775808",
		"extra parameter": "123&x=1",
		"spaces":          " 123",
	}
}

// ParseMarkdown cannot fail, so a bad id degrades to the placeholder with
// no entity — never to a text_url pointing at tg://emoji, which is what
// the link parser made of it before.
func TestParseMarkdown_CustomEmoji_InvalidIDSendsThePlaceholderAlone(t *testing.T) {
	for name, id := range invalidEmojiIDs() {
		plain, entities := ParseMarkdown("hi " + emojiMarkup(robot, id) + " **b**")
		if plain != "hi "+robot+" b" {
			t.Errorf("%s: plain = %q", name, plain)
		}

		if len(entities) != 1 {
			t.Errorf("%s: got %d entities, want the bold alone: %v", name, len(entities), entities)

			continue
		}

		bold, ok := entities[0].(*tg.MessageEntityBold)
		if !ok {
			t.Errorf("%s: got %T, want bold", name, entities[0])

			continue
		}

		if got := preSlice(plain, bold.Offset, bold.Length); got != "b" {
			t.Errorf("%s: bold covers %q", name, got)
		}
	}
}

func TestValidateMarkdown_RejectsAnInvalidCustomEmojiID(t *testing.T) {
	for name, id := range invalidEmojiIDs() {
		err := ValidateMarkdown("hi " + emojiMarkup(robot, id))
		if !errors.Is(err, ErrCustomEmojiID) {
			t.Errorf("%s: ValidateMarkdown = %v, want ErrCustomEmojiID", name, err)
		}
	}
}

// Telegram keeps a custom emoji only on a single emoji and drops it from
// anything else without an error. These are the kinds of "anything else"
// that can be told apart without emoji tables.
func TestParseMarkdown_CustomEmoji_TextPlaceholderSendsTheTextAlone(t *testing.T) {
	for _, alt := range []string{
		"x", "robot", "a b", ":)", "42", "1", "*",
		"\u0440\u043e\u0431\u043e\u0442", "\u044f", "\u65e5",
		" " + robot + " ", robot + " ", "\u00a0" + robot, robot + "\n",
		"**" + robot + "**", "_" + robot + "_", "`" + robot + "`", robot + "x",
		"2" + robot, "12\uFE0F\u20E3",
	} {
		plain, entities := ParseMarkdown("hi " + emojiMarkup(alt, mascot))
		if plain != "hi "+alt {
			t.Errorf("alt %q: plain = %q", alt, plain)
		}

		if len(entities) != 0 {
			t.Errorf("alt %q: got %d entities, want none: %v", alt, len(entities), entities)
		}

		err := ValidateMarkdown("hi " + emojiMarkup(alt, mascot))
		if !errors.Is(err, ErrCustomEmojiPlaceholder) {
			t.Errorf("alt %q: ValidateMarkdown = %v, want ErrCustomEmojiPlaceholder", alt, err)
		}
	}
}

func TestValidateMarkdown_RejectsAFencedBlockAsPlaceholder(t *testing.T) {
	err := ValidateMarkdown(emojiMarkup("```\n"+robot+"\n```", mascot))
	if !errors.Is(err, ErrCustomEmojiPlaceholder) {
		t.Errorf("ValidateMarkdown = %v, want ErrCustomEmojiPlaceholder", err)
	}
}

// Emoji that a check for letters, ASCII or symbols could mistake for text.
func TestValidateMarkdown_AcceptsEveryKindOfEmoji(t *testing.T) {
	for _, alt := range []string{
		robot, star,
		"\u2139", "\u2139\uFE0F", // a letter by Unicode category
		"\u24C2\uFE0F", "\u3299\uFE0F", "\u2122\uFE0F",
		"\u203C\uFE0F", "\u3030\uFE0F", // punctuation
		"1\uFE0F\u20E3", "#\uFE0F\u20E3", "*\uFE0F\u20E3", "1\u20E3", // keycaps
		"\U0001F1E8\U0001F1FF",
		"\U0001F44D\U0001F3FD",
		"\U0001F469\u200D\U0001F469\u200D\U0001F467",
		"\U0001F3F4\U000E0067\U000E0062\U000E0065\U000E006E\U000E0067\U000E007F",
		`\` + robot, `\*` + "\uFE0F\u20E3", // an escape leaves the emoji itself
	} {
		text := "hi " + emojiMarkup(alt, mascot)

		err := ValidateMarkdown(text)
		if err != nil {
			t.Errorf("alt %q: ValidateMarkdown = %v, want nil", alt, err)
		}

		plain, entities := ParseMarkdown(text)

		emojis := customEmojis(entities)
		if len(emojis) != 1 {
			t.Errorf("alt %q: got %d custom emoji, want 1", alt, len(emojis))

			continue
		}

		assertEmoji(t, plain, emojis[0], strings.TrimPrefix(alt, `\`), mascotID)
	}
}

// The default placeholder is what an empty one is sent as, so it must
// never be something the placeholder check itself would refuse.
func TestValidateMarkdown_DefaultPlaceholderPasses(t *testing.T) {
	err := ValidateMarkdown(emojiMarkup("", mascot))
	if err != nil {
		t.Errorf("ValidateMarkdown = %v, want nil for an empty placeholder", err)
	}
}

func TestValidateMarkdown_AcceptsWhatParses(t *testing.T) {
	for _, text := range []string{
		"",
		"plain",
		"**bold** and " + emojiMarkup(robot, mascot),
		emojiMarkup("", "9223372036854775807"),
		"`" + emojiMarkup(robot, "abc") + "`",
		"`" + emojiMarkup("robot", mascot) + "`",
		"```\n" + emojiMarkup(robot, "abc") + "\n```",
		"![pic](https://example.com/a.png)",
	} {
		err := ValidateMarkdown(text)
		if err != nil {
			t.Errorf("ValidateMarkdown(%q) = %v, want nil", text, err)
		}
	}
}

func TestLooksLikeMarkdown_CustomEmoji(t *testing.T) {
	for _, text := range []string{
		emojiMarkup(robot, mascot),
		"done" + emojiMarkup(robot, mascot) + "!",
		"empty alt " + emojiMarkup("", mascot),
	} {
		if !LooksLikeMarkdown(text) {
			t.Errorf("LooksLikeMarkdown(%q) = false, want true", text)
		}
	}

	if LooksLikeMarkdown("an image ![pic](https://example.com/a.png) is no markup here") {
		t.Error("a plain image link tripped the custom emoji hint")
	}
}
