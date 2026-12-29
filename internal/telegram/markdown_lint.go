package telegram

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
)

// LooksLikeMarkdown reports whether text contains constructs the
// CommonMark parser would transform, so a plain-mode send can be
// flagged before the formatting silently ships as literal characters.
// It asks the parser itself; needsCommonMark says which of its findings
// count. A fence counts wherever it stands, one that nothing closes too.
//
// The parser takes quadratic time in the worst case, so it gets no more of
// the text than a commonmark message may hold.
func LooksLikeMarkdown(text string) bool {
	if strings.Contains(text, fenceBacktick) || strings.Contains(text, fenceTilde) {
		return true
	}

	runes := []rune(text)
	plain, entities := parseMarkdown(string(runes[:min(len(runes), MaxMarkdownSource)]))
	units := utf16.Encode([]rune(plain))
	manyBars := strings.Count(text, markerSpoiler) > 2

	return slices.ContainsFunc(entities, func(ent rawEntity) bool {
		return needsCommonMark(units, ent) || (manyBars && isDoubledOrLink(ent))
	})
}

// needsCommonMark reports whether an entity the parser found in a plain-mode
// text is markup rather than a coincidence.
//
// Links and doubled markers have to begin a word, and the markers have to
// touch what they enclose, or code would count: "(a||b||c)", "2**3**2" and the
// Go generic "Foo[T](x)" are a spoiler, bold and a link to the parser.
// __init__ does count: commonmark mode would underline it. An image is a link
// behind a "!" to the parser, so it does not count either, unless its target
// is a custom emoji the parser could not read.
//
// Italics and quotes are left out as too common in ordinary prose
// (multiplication, snake_case, quoted replies), and indented code because
// that is how people paste logs.
func needsCommonMark(units []uint16, ent rawEntity) bool {
	switch ent.kind {
	case EntityTypeCode, kindAutolink, EntityTypeCustomEmoji,
		kindCustomEmojiBadID, kindCustomEmojiBadAlt, kindCustomEmojiInLink, kindCustomEmojiNotImage,
		kindSpoilerMarks:
		return true
	case EntityTypeTextURL:
		return beginsWord(units, ent.start) ||
			strings.HasPrefix(strings.TrimLeft(ent.extra, targetBlank+"<"), customEmojiURL)
	case EntityTypeBold, EntityTypeUnderline, EntityTypeStrike, EntityTypeSpoiler:
		return ent.length > 0 && beginsWord(units, ent.start) &&
			!unicode.IsSpace(rune(units[ent.start])) && !unicode.IsSpace(rune(units[ent.start+ent.length-1]))
	default:
		return false
	}
}

// isDoubledOrLink reports whether the entity is a link or comes from a doubled
// marker. Beside three or more "||" one of those can stand right before it as
// text, so where it begins tells nothing.
func isDoubledOrLink(ent rawEntity) bool {
	switch ent.kind {
	case EntityTypeTextURL, EntityTypeBold, EntityTypeUnderline, EntityTypeStrike:
		return true
	default:
		return false
	}
}

func beginsWord(units []uint16, pos int) bool {
	return pos == 0 || unicode.IsSpace(rune(units[pos-1]))
}
