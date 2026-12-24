package telegram

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// inlineMarker defines a Markdown inline marker pattern.
type inlineMarker struct {
	open  string
	close string
	kind  string

	// tight markers do not open before whitespace or close after it.
	tight bool
}

// markerBoldStrong / markerUnderlineStrong are the doubled inline-marker
// patterns. Bold and underline use the same characters as italic, so they
// must be matched first and as a single token rather than as two italic
// markers in a row.
const (
	markerBoldStrong      = "**"
	markerUnderlineStrong = "__"
	markerStrike          = "~~"
	markerSpoiler         = "||"
	markerCode            = "`"
	markerItalicAsterisk  = "*"
	markerItalicUnderline = "_"
)

// getInlineMarkers returns markers in priority order (longest first). A
// code span is never tight: whitespace inside it is content.
func getInlineMarkers(tight bool) []inlineMarker {
	return []inlineMarker{
		{markerBoldStrong, markerBoldStrong, EntityTypeBold, tight},
		{markerUnderlineStrong, markerUnderlineStrong, EntityTypeUnderline, tight},
		{markerStrike, markerStrike, EntityTypeStrike, tight},
		{markerSpoiler, markerSpoiler, EntityTypeSpoiler, tight},
		{markerCode, markerCode, EntityTypeCode, false},
		{markerItalicAsterisk, markerItalicAsterisk, EntityTypeItalic, tight},
		{markerItalicUnderline, markerItalicUnderline, EntityTypeItalic, tight},
	}
}

// extractInlineEntities parses inline Markdown markers from text.
func extractInlineEntities(
	text string, existing []rawEntity,
) (string, []rawEntity) {
	entities := append([]rawEntity{}, existing...)
	plain, ents := parseInline(text, false)
	entities = append(entities, ents...)

	return plain, entities
}

// parseInline processes text character by character for inline markers.
func parseInline(text string, tight bool) (string, []rawEntity) {
	var result strings.Builder

	var entities []rawEntity

	pos := 0
	for pos < len(text) {
		if text[pos] == '\\' && pos+1 < len(text) {
			result.WriteByte('\\')
			result.WriteByte(text[pos+1])
			pos += 2

			continue
		}

		if handled, newPos := tryAutolink(text, pos, &result, &entities); handled {
			pos = newPos

			continue
		}

		if handled, newPos := tryCustomEmoji(text, pos, &result, &entities); handled {
			pos = newPos

			continue
		}

		if handled, newPos := tryLink(text, pos, &result, &entities); handled {
			pos = newPos

			continue
		}

		handled, newPos := tryMarker(text, pos, tight, &result, &entities)
		if handled {
			pos = newPos

			continue
		}

		result.WriteByte(text[pos])

		pos++
	}

	return result.String(), entities
}

// kindAutolink marks a text_url entity that came from a `<url>` autolink
// rather than a `[text](url)` link, so removeEscapes can preserve the
// inner verbatim text per CommonMark §6.3.
const kindAutolink = "autolink"

// tryAutolink attempts to parse an angle-bracket autolink at position
// (CommonMark §6.3: `<https://x.com>`, `<mailto:a@b>`). The display text
// equals the URL itself; the surrounding `<>` are stripped.
//
//nolint:gocritic // unnamedResult conflicts with nonamedreturns linter.
func tryAutolink(
	text string, pos int,
	result *strings.Builder, entities *[]rawEntity,
) (bool, int) {
	inner := autolinkAt(text, pos)
	if inner == "" {
		return false, pos
	}

	start := utf16Len(result.String())

	result.WriteString(inner)
	*entities = append(*entities, rawEntity{
		start: start, length: utf16Len(inner),
		kind: kindAutolink, extra: inner,
	})

	return true, pos + len("<") + len(inner) + len(">")
}

// autolinkAt returns the URL of the autolink that starts at pos, or "".
func autolinkAt(text string, pos int) string {
	if text[pos] != '<' {
		return ""
	}

	// Stopping at the first character no autolink may hold keeps a run of
	// "<" from rescanning the whole text at each one.
	rest := text[pos+1:]

	end := strings.IndexAny(rest, notInAutolink)
	if end == -1 || rest[end] != '>' || !looksLikeAutolinkURL(rest[:end]) {
		return ""
	}

	return rest[:end]
}

// notInAutolink are the characters that end an autolink or rule it out.
const notInAutolink = " \t\n<>"

// looksLikeAutolinkURL reports whether s is a plausible autolink target.
// Per CommonMark, an autolink content is a URI (containing `://`) or an
// email address; we additionally accept the common `mailto:` prefix
// without insisting on `://`. The check is intentionally loose — the
// stricter validation happens client-side when the user clicks the link.
func looksLikeAutolinkURL(content string) bool {
	if content == "" {
		return false
	}

	return strings.Contains(content, "://") || strings.HasPrefix(content, "mailto:")
}

// bracketLink is a `[text](target)` read by parseBracketLink. end is the
// position after the closing parenthesis.
type bracketLink struct {
	text       string
	target     string
	end        int
	holdsEmoji bool
}

// parseBracketLink reads the `[text](target)` whose opening bracket is at
// open. The closing bracket is the one that balances it, as in CommonMark
// §6.3: brackets that are escaped or sit inside a code span or an autolink
// do not count, and text that holds another link is not a link itself —
// the inner one is. A custom emoji in the text is reported instead, so
// that the caller can refuse the pair rather than send half of it.
func parseBracketLink(text string, open int) (bracketLink, bool) {
	var (
		// images has an entry per bracket opened inside the text, true
		// for one that follows an unescaped "!".
		images     []bool
		holdsEmoji bool
	)

	lastParen := strings.LastIndexByte(text, ')')
	bang := -1
	pos := open + 1

	for pos < lastParen {
		if next := skipVerbatim(text, pos); next > pos {
			pos = next

			continue
		}

		switch text[pos] {
		case '!':
			bang = pos
		case '[':
			images = append(images, bang == pos-1)
		case ']':
			target, end := linkTarget(text, pos+1)
			hasTarget := end != -1

			if len(images) == 0 {
				return bracketLink{text: text[open+1 : pos], target: target, end: end, holdsEmoji: holdsEmoji}, hasTarget
			}

			image := images[len(images)-1]
			images = images[:len(images)-1]

			if hasTarget {
				if !isCustomEmojiTarget(image, target) {
					return bracketLink{}, false
				}

				holdsEmoji = true
				pos = end

				continue
			}
		}

		pos++
	}

	return bracketLink{}, false
}

func isCustomEmojiTarget(image bool, target string) bool {
	return image && strings.HasPrefix(target, customEmojiURLPrefix)
}

// linkTarget reads the "(target)" at pos and returns the target without
// its escapes and the position after the closing parenthesis, or -1.
//
//nolint:gocritic // unnamedResult conflicts with nonamedreturns linter.
func linkTarget(text string, pos int) (string, int) {
	rest, opened := strings.CutPrefix(text[pos:], "(")
	if !opened {
		return "", -1
	}

	length := closingParen(rest)
	if length == -1 {
		return "", -1
	}

	target := rest[:length]
	if strings.Contains(target, `\`) {
		target = escapedPunctuation.ReplaceAllString(target, "$1")
	}

	return target, pos + len("(") + length + len(")")
}

// escapedPunctuation matches the backslash escapes of CommonMark §2.4,
// which exist for ASCII punctuation only.
var escapedPunctuation = regexp.MustCompile(`\\([[:punct:]])`)

// maxParenDepth bounds the nesting closingParen follows, which keeps runs
// of unclosed parentheses from being rescanned at every link. CommonMark
// asks for three levels at least.
const maxParenDepth = 8

// closingParen returns the position of the ")" that ends the link target
// text begins with, or -1.
//
// Parentheses inside a target have to balance, as in CommonMark §6.3.
// Where they do not, CommonMark sees no link; here the first ")" ends the
// target, because `[a](https://example.com/x_(y)` has one obvious reading.
// A backslash does not hide that one: `[a](C:\dir\), (b)` must not reach
// into the prose. Whitespace ends the search for a balance for the same
// reason.
func closingParen(text string) int {
	first := strings.IndexByte(text, ')')
	if first == -1 {
		return -1
	}

	depth := 0

	for idx := 0; idx < len(text) && depth <= maxParenDepth; idx++ {
		switch text[idx] {
		case '\\':
			idx++
		case '(':
			depth++
		case ')':
			if depth == 0 {
				return idx
			}

			depth--
		case ' ', '\t', '\n':
			if idx > first {
				return first
			}
		}
	}

	return first
}

// skipVerbatim returns the position after the escape, code span or
// autolink that starts at pos, or pos when none does. It must recognise
// the same spans parseInline does, or a bracket would count here and be
// literal there.
func skipVerbatim(text string, pos int) int {
	switch text[pos] {
	case '\\':
		return min(pos+len(`\x`), len(text))
	case markerCode[0]:
		if length := findClose(text[pos+1:], markerCode); length >= 0 {
			return pos + 1 + length + 1
		}
	case '<':
		if url := autolinkAt(text, pos); url != "" {
			return pos + len("<") + len(url) + len(">")
		}
	}

	return pos
}

// tryLink attempts to parse a [text](url) link at position. A link around
// a custom emoji, or to one, is left unparsed and marked for
// ValidateMarkdown. One with no text has nothing to click and is left as
// written.
//
//nolint:gocritic // unnamedResult conflicts with nonamedreturns linter.
func tryLink(
	text string, pos int,
	result *strings.Builder, entities *[]rawEntity,
) (bool, int) {
	if text[pos] != '[' {
		return false, pos
	}

	link, ok := parseBracketLink(text, pos)
	if !ok {
		return false, pos
	}

	if link.text == "" {
		result.WriteString(text[pos:link.end])

		return true, link.end
	}

	start := utf16Len(result.String())

	if link.holdsEmoji {
		*entities = append(*entities, rawEntity{start: start, kind: kindCustomEmojiInLink, extra: link.target})

		return false, pos
	}

	if strings.HasPrefix(link.target, customEmojiURL) {
		*entities = append(*entities, rawEntity{start: start, kind: kindCustomEmojiNotImage, extra: link.target})

		return false, pos
	}

	linkText, inner := parseLinkText(link)

	shiftEntities(inner, start)
	result.WriteString(linkText)

	*entities = append(*entities, rawEntity{
		start: start, length: utf16Len(linkText),
		kind: EntityTypeTextURL, extra: link.target,
	})
	*entities = append(*entities, inner...)

	return true, link.end
}

// kindVerbatim marks text that keeps its backslashes, as in code, but gets
// no entity.
const kindVerbatim = "verbatim"

// parseLinkText parses the markup inside a link. By the Bot API's nesting
// rules emphasis may combine with a link, while code, a custom emoji and
// another link may not: those leave their text and give up the entity,
// and ValidateMarkdown refuses the emoji. The markers are tight here, so a
// link to "2 * 3 * 4" keeps its asterisks.
func parseLinkText(link bracketLink) (string, []rawEntity) {
	plain, parsed := parseInline(link.text, true)
	kept := make([]rawEntity, 0, len(parsed))

	for _, ent := range parsed {
		switch ent.kind {
		case EntityTypeCode, kindAutolink:
			ent.kind = kindVerbatim
		case EntityTypeCustomEmoji:
			ent.kind, ent.extra = kindCustomEmojiInLink, link.target
		case EntityTypeTextURL:
			continue
		}

		kept = append(kept, ent)
	}

	return plain, kept
}

// Custom emoji use the spelling the Bot API's MarkdownV2 gave them: an
// image whose target is tg://emoji?id=<document id>. The text between the
// brackets is the placeholder the entity sits on — what a client that
// cannot draw the custom emoji shows instead, and what a notification
// preview prints.
const (
	customEmojiOpen      = "!["
	customEmojiURL       = "tg://emoji?"
	customEmojiURLPrefix = customEmojiURL + "id="

	// defaultCustomEmojiAlt stands in for an empty placeholder
	// (`![](tg://emoji?id=...)`). Telegram rejects a zero-length entity,
	// so the entity needs SOME text to sit on, and the parser cannot ask
	// the server for the emoji the pack's author assigned. A neutral face
	// reads as "an emoji was here" wherever the custom one is not drawn.
	defaultCustomEmojiAlt = "\U0001F642"

	// kindCustomEmojiBadID marks a tg://emoji target whose id is not a
	// document id, and kindCustomEmojiBadAlt one whose placeholder cannot
	// be an emoji. kindCustomEmojiInLink marks a link around a custom
	// emoji, and kindCustomEmojiNotImage a link to one. None converts to
	// an entity; ValidateMarkdown reports them.
	kindCustomEmojiBadID    = "custom_emoji_bad_id"
	kindCustomEmojiBadAlt   = "custom_emoji_bad_alt"
	kindCustomEmojiInLink   = "custom_emoji_in_link"
	kindCustomEmojiNotImage = "custom_emoji_not_image"
)

// tryCustomEmoji attempts to parse `![alt](tg://emoji?id=<id>)` at
// position. An image with any other target is left to the rest of the
// parser, which has no image syntax and treats it as "!" plus a link.
//
//nolint:gocritic // unnamedResult conflicts with nonamedreturns linter.
func tryCustomEmoji(
	text string, pos int,
	result *strings.Builder, entities *[]rawEntity,
) (bool, int) {
	if !strings.HasPrefix(text[pos:], customEmojiOpen) {
		return false, pos
	}

	link, ok := parseBracketLink(text, pos+len("!"))
	if !ok || link.holdsEmoji {
		return false, pos
	}

	documentID, isEmoji := strings.CutPrefix(link.target, customEmojiURLPrefix)
	if !isEmoji {
		return false, pos
	}

	alt := link.text
	if alt == "" {
		alt = defaultCustomEmojiAlt
	}

	start := utf16Len(result.String())

	result.WriteString(alt)
	*entities = append(*entities, rawEntity{
		start: start, length: utf16Len(alt),
		kind: customEmojiKind(alt, documentID), extra: documentID,
	})

	return true, link.end
}

// customEmojiKind decides what a parsed custom emoji becomes: the entity,
// or one of the two mistakes ValidateMarkdown names.
func customEmojiKind(alt, documentID string) string {
	switch {
	case !isCustomEmojiID(documentID):
		return kindCustomEmojiBadID
	case !maybeEmoji(alt):
		return kindCustomEmojiBadAlt
	default:
		return EntityTypeCustomEmoji
	}
}

// keycapEmoji matches the only emoji that contain ASCII, such as 1\uFE0F\u20E3.
var keycapEmoji = regexp.MustCompile(`^[0-9#*]\x{FE0F}?\x{20E3}$`)

// maybeEmoji reports whether a placeholder could be exactly one emoji.
//
// Telegram keeps the entity only on such a placeholder and silently drops
// it otherwise — observed on a live account, where "x", a word and two
// emoji in a row each came back as bare text. Telling one emoji from two
// needs Unicode's emoji tables, which the standard library does not carry,
// so that is left to the server. What needs no table is caught: ASCII
// (markup included), whitespace, letters and code blocks.
func maybeEmoji(alt string) bool {
	sent, _ := removeEscapes(alt, nil)

	return keycapEmoji.MatchString(sent) || !strings.ContainsFunc(sent, neverInEmoji)
}

func neverInEmoji(char rune) bool {
	// The information sign is an emoji and a letter by its Unicode category.
	const informationSign = '\u2139'

	return char < utf8.RuneSelf || char == preHolder || unicode.IsSpace(char) ||
		(unicode.IsLetter(char) && char != informationSign)
}

// isCustomEmojiID reports whether s is a custom emoji document id: a
// positive decimal that fits int64, digits only.
func isCustomEmojiID(s string) bool {
	if s == "" || strings.TrimLeft(s, "0123456789") != "" {
		return false
	}

	id, err := strconv.ParseInt(s, 10, 64)

	return err == nil && id > 0
}

// isAlphanumeric reports whether the byte is an ASCII letter or digit.
func isAlphanumeric(b byte) bool {
	return (b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9')
}

// needsWordBoundary reports whether the marker requires word boundaries
// (CommonMark rule: _ only triggers at word boundaries, * works anywhere).
func needsWordBoundary(marker inlineMarker) bool {
	return marker.open == "_"
}

// tryMarker attempts to match an inline marker at position.
//
//nolint:gocritic // unnamedResult conflicts with nonamedreturns linter.
func tryMarker(
	text string, pos int, tight bool,
	result *strings.Builder, entities *[]rawEntity,
) (bool, int) {
	for _, marker := range getInlineMarkers(tight) {
		if !strings.HasPrefix(text[pos:], marker.open) {
			continue
		}

		if needsWordBoundary(marker) &&
			pos > 0 && isAlphanumeric(text[pos-1]) {
			continue
		}

		endPos := matchMarker(text, pos, marker, result, entities)
		if endPos > pos {
			return true, endPos
		}
	}

	return false, pos
}

// matchMarker finds closing marker and builds the entity.
func matchMarker(
	text string, pos int, marker inlineMarker,
	result *strings.Builder, entities *[]rawEntity,
) int {
	after := text[pos+len(marker.open):]
	closeIdx := findMarkerClose(after, marker)

	if closeIdx == -1 {
		return pos
	}

	// Word-boundary check for closing marker: _ must not be
	// followed by an alphanumeric character.
	if needsWordBoundary(marker) {
		endPos := pos + len(marker.open) + closeIdx + len(marker.close)
		if endPos < len(text) && isAlphanumeric(text[endPos]) {
			return pos
		}
	}

	// Nothing to format: usually half of a doubled marker that has no
	// pair, as in "2 ** 3".
	if closeIdx == 0 {
		result.WriteString(marker.open + marker.close)

		return pos + len(marker.open) + len(marker.close)
	}

	inner := after[:closeIdx]
	start := utf16Len(result.String())

	writeMarkerContent(inner, marker, start, result, entities)

	length := utf16Len(result.String()) - start
	*entities = append(*entities, rawEntity{
		start: start, length: length, kind: marker.kind,
	})

	endPos := pos + len(marker.open) + closeIdx + len(marker.close)

	// Stray-marker guard: a doubled-char marker (** __ ~~ ||) followed
	// immediately by the same character would otherwise let the lone
	// char open a new marker (e.g. "**x***" → bold "x" + italic "…"
	// eating the rest of the text). Consume that trailing char as a
	// literal instead so the run stays balanced.
	if isDoubledCharMarker(marker) && endPos < len(text) && text[endPos] == marker.open[0] {
		result.WriteByte(text[endPos])

		endPos++
	}

	return endPos
}

// isDoubledCharMarker reports whether the marker is a 2-byte token
// built from the same byte repeated, like "**" or "__".
func isDoubledCharMarker(marker inlineMarker) bool {
	return len(marker.open) == 2 && marker.open[0] == marker.open[1]
}

// writeMarkerContent writes inner content, parsing nested markers if needed.
func writeMarkerContent(
	inner string, marker inlineMarker, start int,
	result *strings.Builder, entities *[]rawEntity,
) {
	if marker.kind == EntityTypeCode {
		result.WriteString(inner)

		return
	}

	innerPlain, innerEnts := parseInline(inner, marker.tight)

	shiftEntities(innerEnts, start)
	*entities = append(*entities, innerEnts...)

	result.WriteString(innerPlain)
}

// findClose finds the closing marker, skipping escaped characters.
func findClose(text, marker string) int {
	pos := 0
	for pos < len(text) {
		if text[pos] == '\\' && pos+1 < len(text) {
			pos += 2

			continue
		}

		if strings.HasPrefix(text[pos:], marker) {
			return pos
		}

		pos++
	}

	return -1
}

// findMarkerClose finds the marker that closes the one text follows, or -1.
// A tight one has no whitespace on its inner side, as in CommonMark §6.2.
func findMarkerClose(text string, marker inlineMarker) int {
	if !marker.tight {
		return findClose(text, marker.close)
	}

	if first, _ := utf8.DecodeRuneInString(text); unicode.IsSpace(first) {
		return -1
	}

	from := 0

	for {
		found := findClose(text[from:], marker.close)
		if found == -1 {
			return -1
		}

		pos := from + found
		if last, _ := utf8.DecodeLastRuneInString(text[:pos]); !unicode.IsSpace(last) {
			return pos
		}

		// The rest of the run opens something, if anything: the second
		// "*" in "*a **b*" follows an asterisk but closes nothing.
		run := strings.TrimLeft(text[pos:], marker.close[:1])
		from = len(text) - len(run)
	}
}

// shiftEntities adds an offset to all entity start positions.
func shiftEntities(entities []rawEntity, offset int) {
	for idx := range entities {
		entities[idx].start += offset
	}
}
