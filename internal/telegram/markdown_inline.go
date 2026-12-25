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

// getInlineMarkers returns markers in priority order (longest first).
func getInlineMarkers() []inlineMarker {
	return []inlineMarker{
		{markerBoldStrong, markerBoldStrong, EntityTypeBold},
		{markerUnderlineStrong, markerUnderlineStrong, EntityTypeUnderline},
		{markerStrike, markerStrike, EntityTypeStrike},
		{markerSpoiler, markerSpoiler, EntityTypeSpoiler},
		{markerCode, markerCode, EntityTypeCode},
		{markerItalicAsterisk, markerItalicAsterisk, EntityTypeItalic},
		{markerItalicUnderline, markerItalicUnderline, EntityTypeItalic},
	}
}

// extractInlineEntities parses inline Markdown markers from text.
func extractInlineEntities(
	text string, existing []rawEntity,
) (string, []rawEntity) {
	entities := append([]rawEntity{}, existing...)
	plain, ents := parseInline(text, verbatimSpans(text))
	entities = append(entities, ents...)

	return plain, entities
}

// parseInline processes text character by character for inline markers.
// spans is verbatimSpans of text.
func parseInline(text string, spans []int) (string, []rawEntity) {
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

		handled, newPos := tryMarker(text, spans, pos, &result, &entities)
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
// No URL holds a code block.
func looksLikeAutolinkURL(content string) bool {
	if content == "" || strings.ContainsRune(content, preHolder) {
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

// linkTarget reads the "(target)" at pos and returns the target and the
// position after its closing parenthesis, or -1. A parenthesis may be
// escaped, as in CommonMark §2.4; a backslash before anything else stays.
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

	target := strings.ReplaceAll(rest[:length], `\(`, "(")

	// A backslash before the closing parenthesis itself is not in target.
	return strings.ReplaceAll(target, `\)`, ")"), pos + len("(") + length + len(")")
}

// closingParen returns the position of the ")" that ends the link target
// text begins with, or -1.
//
// Parentheses inside a target have to balance, as in CommonMark §6.3.
// Where they do not, CommonMark sees no link; here the first ")" ends the
// target, because `[a](https://example.com/x_(y)` has one obvious reading.
// Escaped ones count too: skipping them would let `[a](C:\dir\), (b)`
// run on into the prose.
func closingParen(text string) int {
	first, depth := -1, 0

	for idx := range len(text) {
		switch {
		case text[idx] == ')' && depth == 0:
			return idx
		case text[idx] == ')':
			depth--

			if first == -1 {
				first = idx
			}
		case first != -1 && leavesTarget(text[idx:]):
			return first
		case text[idx] == '(':
			depth++
		}
	}

	return first
}

// leavesTarget reports whether rest, which follows a possible end of a
// link target, starts with something that belongs to the text after it.
// Stopping at the next target also keeps the search linear over a run of
// custom emoji, whose targets are all read again for every open bracket.
func leavesTarget(rest string) bool {
	return strings.IndexByte(" \t\n", rest[0]) != -1 ||
		strings.HasPrefix(rest, "](") || strings.HasPrefix(rest, string(preHolder))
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

	start := utf16Len(result.String())

	if link.holdsEmoji {
		*entities = append(*entities, rawEntity{start: start, kind: kindCustomEmojiInLink, extra: link.target})

		return false, pos
	}

	if strings.HasPrefix(link.target, customEmojiURL) {
		*entities = append(*entities, rawEntity{start: start, kind: kindCustomEmojiNotImage, extra: link.target})

		return false, pos
	}

	if link.text == "" {
		result.WriteString(text[pos:link.end])

		return true, link.end
	}

	// The placeholder must stay in the text, or substituteCodeBlocks gives
	// every later block the body of the one before it.
	if strings.ContainsRune(link.target, preHolder) {
		return false, pos
	}

	result.WriteString(link.text)
	*entities = append(*entities, rawEntity{
		start: start, length: utf16Len(link.text),
		kind: EntityTypeTextURL, extra: link.target,
	})

	return true, link.end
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

	start := utf16Len(result.String())

	if strings.ContainsRune(documentID, preHolder) {
		*entities = append(*entities, rawEntity{start: start, kind: kindCustomEmojiBadID, extra: documentID})

		return false, pos
	}

	alt := link.text
	if alt == "" {
		alt = defaultCustomEmojiAlt
	}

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

// delimiterRun is a run of one repeated marker character. A run followed
// by whitespace cannot open and one preceded by whitespace cannot close, as
// in CommonMark §6.2. An underscore run also cannot open right after a word
// or close right before one. CommonMark's further condition on punctuation
// is left out: it would keep "**Note:**text" from being bold.
type delimiterRun struct {
	length        int
	opens, closes bool
	// ends is set on a run between a word and punctuation, which
	// CommonMark lets only close.
	ends bool
}

// delimiterRunAt reads the run at pos. When pos is not where the run starts,
// length counts the rest of it, and the rest opens or closes as the whole.
func delimiterRunAt(text string, pos int) delimiterRun {
	run := delimiterRun{length: runLength(text[pos:])}

	before, size := utf8.DecodeLastRuneInString(strings.TrimRight(text[:pos], text[pos:pos+1]))
	if size == 0 {
		before = '\n'
	}

	after, size := utf8.DecodeRuneInString(text[pos+run.length:])
	if size == 0 {
		after = '\n'
	}

	run.opens, run.closes = !unicode.IsSpace(after), !unicode.IsSpace(before)

	run.ends = run.closes && isPunctuation(after) && !isPunctuation(before)

	if text[pos] == markerItalicUnderline[0] {
		run.opens = run.opens && !inWord(before)
		run.closes = run.closes && !inWord(after)
	}

	return run
}

// isPunctuation follows CommonMark, which counts symbols too.
func isPunctuation(char rune) bool {
	return unicode.IsPunct(char) || unicode.IsSymbol(char)
}

// inWord reports whether char is part of a word in any script. An emoji's
// variation selector is a combining mark too, but belongs to no word.
func inWord(char rune) bool {
	return unicode.In(char, unicode.L, unicode.N, unicode.Mn, unicode.Mc) && !unicode.Is(unicode.Variation_Selector, char)
}

// flanks reports whether whitespace decides if the marker may open or
// close. A code span takes whitespace as content. So does a spoiler: one
// that failed to parse would show the text it was meant to hide.
func flanks(marker inlineMarker) bool {
	return marker.open != markerCode && marker.open != markerSpoiler
}

// verbatimSpans returns, for each position in text, the length of the
// escape, code span, autolink, link, custom emoji or spoiler that starts
// there, or 0. The search for a closing marker steps over them: a marker
// that closed inside one would break it, and show what a spoiler hides.
func verbatimSpans(text string) []int {
	spans := make([]int, len(text))

	for pos := 0; pos < len(text); {
		if end := verbatimEnd(text, pos); end > pos {
			spans[pos] = end - pos
			pos = end

			continue
		}

		// What stands inside a spoiler is parsed too, and needs its own spans.
		spans[pos] = closeSpoiler(text[pos:])
		pos++
	}

	return spans
}

// verbatimEnd returns the position after the construct at pos whose content
// is not parsed for markers, or pos when there is none.
func verbatimEnd(text string, pos int) int {
	if end := skipVerbatim(text, pos); end > pos {
		return end
	}

	var (
		discarded strings.Builder
		entities  []rawEntity
	)

	if handled, end := tryCustomEmoji(text, pos, &discarded, &entities); handled {
		return end
	}

	_, end := tryLink(text, pos, &discarded, &entities)

	return end
}

// closeSpoiler returns the length of the spoiler text begins with, or 0.
// One with whitespace inside its markers does not count: the bars of
// "*a || b* or *c || d*" are more likely text.
func closeSpoiler(text string) int {
	rest, opened := strings.CutPrefix(text, markerSpoiler)
	if !opened {
		return 0
	}

	length := findClose(rest, markerSpoiler)
	if length <= 0 || strings.TrimSpace(rest[:length]) != rest[:length] {
		return 0
	}

	return len(markerSpoiler) + length + len(markerSpoiler)
}

// closingMarker finds the marker that closes one opened right before text.
// A marker opened on the way is paired off first, so that "*a **b** c*"
// closes at its end.
func closingMarker(text string, spans []int, marker inlineMarker) int {
	if marker.open == markerSpoiler {
		return closingBars(text)
	}

	if !flanks(marker) {
		return findClose(text, marker.close)
	}

	pairs := openPairs{width: len(marker.close)}

	for pos := 0; pos < len(text); {
		switch {
		case spans[pos] > 0 && pos+spans[pos] <= len(text):
			pos += spans[pos]
		case text[pos] == '\\':
			pos += len(`\x`)
		case text[pos] == marker.close[0]:
			run := delimiterRunAt(text, pos)
			if skip := pairs.closeAt(run); skip != -1 {
				return pos + skip
			}

			pos += run.length
		default:
			pos++
		}
	}

	return -1
}

// closingBars finds the bars that end a spoiler opened right before text.
// Bars followed by whitespace may be plain text, so they do not end on bars
// that open a spoiler of their own: that would show what it hides.
func closingBars(text string) int {
	length := findClose(text, markerSpoiler)
	if length == -1 || strings.TrimLeftFunc(text, unicode.IsSpace) == text || closeSpoiler(text[length:]) == 0 {
		return length
	}

	return -1
}

// openPairs tracks the markers opened since the one of the given width whose
// end is sought. A single marker counts them in open by the character, a
// doubled one by the doubled marker. inner is a doubled marker inside a word
// that may open or be literal: it takes a later doubled marker as its end,
// but does not keep a single one from closing.
type openPairs struct {
	width int
	open  int
	inner bool
}

// closeAt takes the next run and returns the position in it of the closing
// marker, or -1 when the run does not hold it.
func (pairs *openPairs) closeAt(run delimiterRun) int {
	const doubled = 2

	if pairs.width == doubled {
		return pairs.closeDoubledAt(run)
	}

	if !run.closes {
		if run.opens {
			pairs.open += run.length
		}

		return -1
	}

	left := run.length
	if pairs.inner && left >= doubled {
		left -= doubled
		pairs.inner = false
	}

	paired := min(left, pairs.open)
	pairs.open -= paired
	left -= paired

	if left == 0 {
		return -1
	}

	if run.opens && !run.ends && left == doubled {
		pairs.inner = true

		return -1
	}

	return run.length - left
}

func (pairs *openPairs) closeDoubledAt(run delimiterRun) int {
	switch {
	case run.length < pairs.width:
		return -1
	case run.closes && pairs.open == 0:
		return 0
	case run.closes:
		pairs.open--
	case run.opens:
		pairs.open++
	}

	return -1
}

// tryMarker attempts to match an inline marker at position.
//
//nolint:gocritic // unnamedResult conflicts with nonamedreturns linter.
func tryMarker(
	text string, spans []int, pos int,
	result *strings.Builder, entities *[]rawEntity,
) (bool, int) {
	for _, marker := range getInlineMarkers() {
		if !strings.HasPrefix(text[pos:], marker.open) {
			continue
		}

		if flanks(marker) && !delimiterRunAt(text, pos).opens {
			continue
		}

		endPos := matchMarker(text, spans, pos, marker, result, entities)
		if endPos > pos {
			return true, endPos
		}
	}

	return false, pos
}

// matchMarker finds closing marker and builds the entity.
func matchMarker(
	text string, spans []int, pos int, marker inlineMarker,
	result *strings.Builder, entities *[]rawEntity,
) int {
	after := text[pos+len(marker.open):]
	spans = spans[pos+len(marker.open):]

	if strings.HasPrefix(after, marker.close) {
		// The second underscore of "__a_" opens an italic of its own.
		if marker.open == markerItalicUnderline && !delimiterRunAt(text, pos).closes {
			return pos
		}

		// Nothing to format: usually half of a doubled marker that has no
		// pair, as in "a**b".
		result.WriteString(marker.open + marker.close)

		return pos + len(marker.open) + len(marker.close)
	}

	closeIdx := closingMarker(after, spans, marker)
	if closeIdx == -1 {
		return pos
	}

	inner := after[:closeIdx]
	start := utf16Len(result.String())

	writeMarkerContent(inner, spans[:closeIdx], marker, start, result, entities)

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
	inner string, spans []int, marker inlineMarker, start int,
	result *strings.Builder, entities *[]rawEntity,
) {
	if marker.kind == EntityTypeCode {
		result.WriteString(inner)

		return
	}

	innerPlain, innerEnts := parseInline(inner, spans)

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

// shiftEntities adds an offset to all entity start positions.
func shiftEntities(entities []rawEntity, offset int) {
	for idx := range entities {
		entities[idx].start += offset
	}
}
