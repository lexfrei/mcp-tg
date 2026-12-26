package telegram

import (
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/gotd/td/tg"
)

// removeEscapes strips backslash escapes and adjusts entity offsets. Per
// CommonMark §6.1, backslash escapes are inert inside code spans — the
// inner text is taken verbatim, so we skip escape processing for any
// position inside an inline-code entity.
func removeEscapes(
	text string, entities []rawEntity,
) (string, []rawEntity) {
	var result strings.Builder

	mapping := buildCharMapping(text, &result, codeEntityRanges(entities))

	adjusted := adjustEntities(entities, mapping)

	return result.String(), adjusted
}

// codeEntityRanges returns the [start, start+length) ranges of entities
// whose inner text must be taken verbatim — inline code spans (CommonMark
// §6.1) and angle-bracket autolinks (§6.3). Pre entities are out of scope
// here: their bodies live in the `blocks` slice during this pass and are
// spliced back only by substituteCodeBlocks afterwards.
func codeEntityRanges(entities []rawEntity) []stripRange {
	var ranges []stripRange

	for _, ent := range entities {
		if ent.kind == EntityTypeCode || ent.kind == kindAutolink {
			ranges = append(ranges, stripRange{start: ent.start, length: ent.length})
		}
	}

	return ranges
}

func isInsideRanges(pos int, ranges []stripRange) bool {
	for _, r := range ranges {
		if pos >= r.start && pos < r.start+r.length {
			return true
		}
	}

	return false
}

// buildCharMapping processes escapes and returns the old-to-new offset
// map, indexed by UTF-16 code unit like the entity offsets it serves: a
// rune outside the BMP takes two slots. Positions inside skipRanges are
// treated as literal — backslashes there stay in the output rather than
// escaping the next character.
func buildCharMapping(
	text string, result *strings.Builder, skipRanges []stripRange,
) []int {
	runes := []rune(text)
	mapping := make([]int, 0, len(runes)+1)
	newPos := 0

	for idx := 0; idx < len(runes); idx++ {
		if runes[idx] == '\\' && idx+1 < len(runes) && !isInsideRanges(len(mapping), skipRanges) {
			mapping = append(mapping, newPos)
			idx++

			result.WriteRune(runes[idx])

			newPos += utf16Width(runes[idx])
			for range utf16Width(runes[idx]) {
				mapping = append(mapping, newPos)
			}

			continue
		}

		result.WriteRune(runes[idx])

		for unit := range utf16Width(runes[idx]) {
			mapping = append(mapping, newPos+unit)
		}

		newPos += utf16Width(runes[idx])
	}

	return append(mapping, newPos)
}

// utf16Width returns how many UTF-16 code units a rune encodes to.
func utf16Width(char rune) int {
	if utf16.RuneLen(char) == surrogatePairLen {
		return surrogatePairLen
	}

	return 1
}

// surrogatePairLen is the UTF-16 length of a rune outside the BMP.
const surrogatePairLen = 2

// adjustEntities recalculates entity offsets after escape removal.
func adjustEntities(
	entities []rawEntity, mapping []int,
) []rawEntity {
	if len(entities) == 0 {
		return entities
	}

	adjusted := make([]rawEntity, len(entities))
	copy(adjusted, entities)

	for idx := range adjusted {
		adjusted[idx] = remapEntity(adjusted[idx], mapping)
	}

	return adjusted
}

// remapEntity converts a single entity's start and length using the mapping.
// Both ends of the entity range are translated so that an escape sequence
// inside the entity (e.g. blockquote covering "hello \\* world") shrinks the
// length along with the cleaned text.
//
// mapping and entity offsets are both in UTF-16 code units.
func remapEntity(ent rawEntity, mapping []int) rawEntity {
	end := ent.start + ent.length

	if ent.start < len(mapping) {
		newStart := mapping[ent.start]

		if end < len(mapping) {
			ent.length = mapping[end] - newStart
		}

		ent.start = newStart
	}

	return ent
}

// toTelegramEntities converts rawEntity slice to Telegram entity types.
// An entity left with no text is dropped: Telegram rejects length zero.
func toTelegramEntities(
	entities []rawEntity,
) []tg.MessageEntityClass {
	if len(entities) == 0 {
		return nil
	}

	result := make([]tg.MessageEntityClass, 0, len(entities))

	for _, ent := range entities {
		if ent.length <= 0 {
			continue
		}

		tgEnt := convertEntity(ent)
		if tgEnt != nil {
			result = append(result, tgEnt)
		}
	}

	return result
}

// convertEntity maps a rawEntity to the corresponding tg entity type.
// Kinds that carry nothing but a range are handled here; the ones with a
// URL, a language or a document id go through convertEntityWithExtra.
func convertEntity(ent rawEntity) tg.MessageEntityClass {
	switch ent.kind {
	case EntityTypeBold:
		return &tg.MessageEntityBold{
			Offset: ent.start, Length: ent.length,
		}
	case EntityTypeItalic:
		return &tg.MessageEntityItalic{
			Offset: ent.start, Length: ent.length,
		}
	case EntityTypeCode:
		return &tg.MessageEntityCode{
			Offset: ent.start, Length: ent.length,
		}
	case EntityTypeStrike:
		return &tg.MessageEntityStrike{
			Offset: ent.start, Length: ent.length,
		}
	case EntityTypeUnderline:
		return &tg.MessageEntityUnderline{
			Offset: ent.start, Length: ent.length,
		}
	case EntityTypeSpoiler:
		return &tg.MessageEntitySpoiler{
			Offset: ent.start, Length: ent.length,
		}
	case EntityTypeBlockquote:
		return &tg.MessageEntityBlockquote{
			Offset: ent.start, Length: ent.length,
			Collapsed: ent.extra == expandableQuote,
		}
	default:
		return convertEntityWithExtra(ent)
	}
}

// convertEntityWithExtra maps the kinds whose entity carries metadata
// beyond its range. An unknown kind converts to no entity.
func convertEntityWithExtra(ent rawEntity) tg.MessageEntityClass {
	switch ent.kind {
	case EntityTypePre:
		return &tg.MessageEntityPre{
			Offset: ent.start, Length: ent.length,
			Language: ent.extra,
		}
	case EntityTypeTextURL, kindAutolink:
		return &tg.MessageEntityTextURL{
			Offset: ent.start, Length: ent.length,
			URL: ent.extra,
		}
	case EntityTypeCustomEmoji:
		return customEmojiEntity(ent)
	case kindMentionName:
		return mentionEntity(ent)
	case kindDate:
		return dateEntity(ent)
	default:
		return nil
	}
}

// customEmojiEntity builds the entity for a parsed custom emoji. The id
// was checked by isCustomEmojiID when the entity was parsed.
func customEmojiEntity(ent rawEntity) tg.MessageEntityClass {
	documentID, err := strconv.ParseInt(ent.extra, 10, 64)
	if err != nil {
		return nil
	}

	return &tg.MessageEntityCustomEmoji{
		Offset: ent.start, Length: ent.length,
		DocumentID: documentID,
	}
}
