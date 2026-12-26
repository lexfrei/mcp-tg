package telegram

import (
	"regexp"
	"strconv"
	"strings"
	"sync"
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
//
// List markers, underscores inside words and blanks to fill in are sure to
// stay as written only in a text that cannot hold a spoiler. In any other,
// the marker they used to pair with could pair with one inside the spoiler
// and leave its text readable.
func extractInlineEntities(
	text string, existing []rawEntity,
) (string, []rawEntity) {
	entities := append([]rawEntity{}, existing...)

	if mayHoldSpoiler(text) {
		plain, ents := parseInline(text, newReading(false))

		return plain, append(entities, ents...)
	}

	plain, ents := parseInline(holdBullets(text), newReading(true))

	for idx := range ents {
		ents[idx].extra = releaseBullets(ents[idx].extra)
	}

	return releaseBullets(plain), append(entities, ents...)
}

// mayHoldSpoiler reports whether text has the two markers a spoiler takes.
// It runs after the code blocks are out, so theirs do not count; those in a
// code span do, because what ends as one depends on the other markers.
func mayHoldSpoiler(text string) bool {
	return strings.Count(text, markerSpoiler) > 1
}

// parseInline processes text character by character for inline markers.
// read.noSpoiler leaves the underscores inside words of any script and those of
// a blank to fill in alone, looks for closing markers with findPairClose,
// reads code spans with codeSpanAt, and lets endsTarget and escapedInURL
// decide where a link target ends.
func parseInline(text string, read *reading) (string, []rawEntity) {
	var result strings.Builder

	var entities []rawEntity

	pos := 0
	for pos < len(text) {
		handled, newPos := trySpan(text, pos, read, &result, &entities)
		if !handled {
			handled, newPos = tryMarker(text, pos, read, &result, &entities)
		}

		if handled {
			pos = newPos

			continue
		}

		result.WriteByte(text[pos])

		pos++
	}

	return result.String(), entities
}

// trySpan parses what stands at pos and is no marker: an escape, an
// autolink, a custom emoji or a link. In the text of a link they are left as
// written, and so is inline code.
//
//nolint:gocritic // unnamedResult conflicts with nonamedreturns linter.
func trySpan(
	text string, pos int, read *reading,
	result *strings.Builder, entities *[]rawEntity,
) (bool, int) {
	if read.linkText {
		end := skipVerbatim(text, pos, read)
		result.WriteString(text[pos:end])

		return end > pos, end
	}

	if text[pos] == '\\' && pos+1 < len(text) {
		result.WriteString(text[pos : pos+len(`\x`)])

		return true, pos + len(`\x`)
	}

	if handled, newPos := tryAutolink(text, pos, result, entities); handled {
		return true, newPos
	}

	if handled, newPos := tryCustomEmoji(text, pos, read, result, entities); handled {
		return true, newPos
	}

	return tryLink(text, pos, read, result, entities)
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

// reading keeps what was found by reading on from a position of the text, so
// that it is read once. A bracket that opens no link, a run of backticks
// that opens no code span or a target without an end takes the rest of the
// text, and every bracket before it and every search for a closing marker
// meets it again.
//
// A position is known by its distance from the end of the message, or of the
// link text when that is what is read: the functions get tails of the text
// parseInline was given, and tail is what stands behind that text.
type reading struct {
	noSpoiler bool
	linkText  bool
	tail      int
	codeEnds  map[int]int
	targets   map[int]foundTarget
	links     map[int]foundLink

	// The runs of the marker tried last and of the one that would close it.
	// Every marker of a run asks for the bounds of the whole run.
	opening, closing markerRun
}

type foundTarget struct {
	target string
	length int
}

type foundLink struct {
	link bracketLink
	ok   bool
}

func newReading(noSpoiler bool) *reading {
	return &reading{
		noSpoiler: noSpoiler,
		codeEnds:  map[int]int{},
		targets:   map[int]foundTarget{},
		links:     map[int]foundLink{},
	}
}

// parseLinkText is parseInline for the text of a link. Its first line does not
// begin a line of the message, so only the later ones can be list items.
func parseLinkText(text string) (string, []rawEntity) {
	first, rest, found := strings.Cut(text, "\n")
	if found {
		text = first + "\n" + holdBullets(rest)
	}

	plain, entities := parseInline(text, newLinkTextReading())

	return releaseBullets(plain), entities
}

// newLinkTextReading returns the reading for the text of a link. That text
// has its end already, so nothing in it can pair with a marker of a spoiler
// outside, and it is read as in a message without one. Only markers are
// markup there: the Bot API's nesting rules let a link contain no code, custom
// emoji or other link.
func newLinkTextReading() *reading {
	read := newReading(true)
	read.linkText = true

	return read
}

// inside returns the reading for the text between two markers, which has rest
// more bytes behind it. It shares what was found, because findPairClose steps
// over code spans and links. The exception is a link with a code block in its
// target, which skipLink leaves alone: the inner text may end inside it, so
// whatever goes past that end is read afresh. findClose may end anywhere, and
// then nothing is shared.
func (read *reading) inside(rest int) *reading {
	if !read.noSpoiler {
		return newReading(false)
	}

	inner := *read
	inner.tail += rest
	inner.opening, inner.closing = markerRun{}, markerRun{}

	return &inner
}

// codeEnd returns the position after the code span at pos, or after the run
// of backticks that opens none.
func (read *reading) codeEnd(text string, pos int) int {
	key := read.tail + len(text) - pos

	length, known := read.codeEnds[key]
	if !known || pos+length > len(text) {
		_, length = codeSpanAt(text[pos:], 0)
		read.codeEnds[key] = length
	}

	return pos + length
}

// linkTarget returns the target in the "(target)" at pos and the position
// after its closing parenthesis, or -1.
//
//nolint:gocritic // unnamedResult conflicts with nonamedreturns linter.
func (read *reading) linkTarget(text string, pos int) (string, int) {
	if !strings.HasPrefix(text[pos:], "(") {
		return "", -1
	}

	key := read.tail + len(text) - pos

	found, known := read.targets[key]
	if !known || pos+found.length > len(text) {
		found.target, found.length = linkTarget(text[pos:], read.noSpoiler)
		read.targets[key] = found
	}

	if found.length == -1 {
		return "", -1
	}

	return found.target, pos + found.length
}

// bracketLink is parseBracketLink for the bracket at open.
func (read *reading) bracketLink(text string, open int) (bracketLink, bool) {
	key := read.tail + len(text) - open

	found, known := read.links[key]
	if !known || open+found.link.end > len(text) {
		found.link, found.ok = parseBracketLink(text[open:], read)
		read.links[key] = found
	}

	link := found.link
	link.end += open

	return link, found.ok
}

// parseBracketLink reads the `[text](target)` that text begins with. The
// closing bracket is the one that balances it, as in CommonMark
// §6.3: brackets that are escaped or sit inside a code span or an autolink
// do not count, and text that holds another link is not a link itself —
// the inner one is. A custom emoji in the text is reported instead, so
// that the caller can refuse the pair rather than send half of it.
func parseBracketLink(text string, read *reading) (bracketLink, bool) {
	var (
		// images has an entry per bracket opened inside the text, true
		// for one that follows an unescaped "!".
		images     []bool
		holdsEmoji bool
	)

	lastParen := strings.LastIndexByte(text, ')')
	bang := -1
	pos := len("[")

	for pos < lastParen {
		if next := skipVerbatim(text, pos, read); next > pos {
			pos = next

			continue
		}

		switch text[pos] {
		case '!':
			bang = pos
		case '[':
			images = append(images, bang == pos-1)
		case ']':
			target, end := read.linkTarget(text, pos+1)
			hasTarget := end != -1

			if len(images) == 0 {
				return bracketLink{text: text[len("["):pos], target: target, end: end, holdsEmoji: holdsEmoji}, hasTarget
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

// linkTarget reads the "(target)" that text begins with and returns the
// target and the length of it all, or -1.
//
//nolint:gocritic // unnamedResult conflicts with nonamedreturns linter.
func linkTarget(text string, noSpoiler bool) (string, int) {
	rest := text[len("("):]

	length := closingParen(rest, noSpoiler)
	if length == -1 {
		return "", -1
	}

	return targetURL(rest[:length]), len("(") + length + len(")")
}

// targetURL returns the address in what stands between the parentheses of a
// link: without a quoted title, which no Telegram entity can carry, and
// without the angle brackets around it. A parenthesis may be escaped, as in
// CommonMark §2.4; a backslash before anything else stays.
func targetURL(raw string) string {
	// tryLink has to see the code block, wherever it stands.
	if strings.ContainsRune(raw, preHolder) {
		return unescapeAny(raw, "()")
	}

	// Trimming behind every quote instead would read a long blank tail each time.
	trimmed := len(strings.TrimRight(raw, targetBlank))

	for idx := range len(raw) {
		if end := titleEnd(raw, idx); end != -1 && end >= trimmed {
			raw = raw[:idx]

			break
		}
	}

	inner := strings.Trim(raw, targetBlank)
	if end := angleEnd(inner); end == len(inner) && inner != "<>" {
		return unescapeAny(inner[1:end-1], "()<>")
	}

	return unescapeAny(raw, "()")
}

// unescapeAny drops the backslash before each of the characters.
func unescapeAny(text, chars string) string {
	for _, char := range chars {
		text = strings.ReplaceAll(text, `\`+string(char), string(char))
	}

	return text
}

// targetBlank is the whitespace that may stand around the parts of a link
// target.
const targetBlank = " \t"

// titleEnd returns the position after the quoted title that follows the
// whitespace beginning at pos, or -1. A title is on one line and has a
// target before it.
func titleEnd(text string, pos int) int {
	if pos == 0 || pos == len(text) || !isTargetBlank(text[pos]) || isTargetBlank(text[pos-1]) {
		return -1
	}

	quoted := strings.TrimLeft(text[pos:], targetBlank)
	if quoted == "" || (quoted[0] != '"' && quoted[0] != '\'') {
		return -1
	}

	length := findClose(quoted[1:], quoted[:1])
	if length == -1 || strings.Contains(quoted[:length+1], "\n") {
		return -1
	}

	return len(text) - len(quoted) + 1 + length + 1
}

func isTargetBlank(char byte) bool {
	return strings.IndexByte(targetBlank, char) != -1
}

// angleEnd returns the position after the "<target>" that text begins with,
// or -1.
func angleEnd(text string) int {
	if !strings.HasPrefix(text, "<") {
		return -1
	}

	for idx := 1; idx < len(text); idx++ {
		switch text[idx] {
		case '\\':
			if !strings.HasPrefix(text[idx+1:], "\n") {
				idx++
			}
		case '>':
			return idx + 1
		case '<', '\n':
			return -1
		}
	}

	return -1
}

// closingParen returns the position of the ")" that ends the link target
// text begins with, or -1.
//
// Parentheses inside a target have to balance, as in CommonMark §6.3.
// Where they do not, CommonMark sees no link; here the first ")" ends the
// target, because `[a](https://example.com/x_(y)` has one obvious reading.
// Escaped ones count too: skipping them would let `[a](C:\dir\), (b)`
// run on into the prose. With noSpoiler, titledParen and escapedInURL may
// decide otherwise, and a line break is allowed nowhere.
func closingParen(text string, noSpoiler bool) int {
	first, depth := -1, 0
	inURL := false

	for idx := range len(text) {
		inURL = inURL || startsEscapes(text[idx:], noSpoiler)

		if end, ends := endsTarget(text, idx, first, noSpoiler); ends {
			return end
		}

		switch {
		case text[idx] == ')' && depth == 0 && !escapedInURL(text, idx, inURL):
			return idx
		case text[idx] == ')':
			depth = max(depth-1, 0)

			if first == -1 {
				first = idx
			}
		case text[idx] == '(':
			depth++
		}
	}

	return first
}

// endsTarget reports whether the search for the closing parenthesis is over
// at idx, and returns its position, or -1 when there is no target. first is
// the possible end found so far, or -1.
func endsTarget(text string, idx, first int, noSpoiler bool) (int, bool) {
	if noSpoiler {
		if end := titledParen(text, idx); end != -1 {
			return end, true
		}

		// ValidateMarkdown has to see a custom emoji to refuse its id.
		if text[idx] == '\n' && !strings.HasPrefix(text, customEmojiURL) {
			return first, true
		}
	}

	return first, first != -1 && leavesTarget(text[idx:])
}

// titledParen returns the position of the parenthesis that closes the
// target text begins with, when idx is where its angle brackets open or its
// title begins, or -1. Either may hold any parenthesis.
func titledParen(text string, idx int) int {
	end := titleEnd(text, idx)

	if text[idx] == '<' && strings.Trim(text[:idx], targetBlank) == "" && angleEnd(text[idx:]) != -1 {
		end = idx + angleEnd(text[idx:])

		if title := titleEnd(text, end); title != -1 {
			end = title
		}
	}

	if end == -1 {
		return -1
	}

	closing := len(text) - len(strings.TrimLeft(text[end:], targetBlank))
	if !strings.HasPrefix(text[closing:], ")") {
		return -1
	}

	return closing
}

// startsEscapes reports whether rest begins with what makes the target a URL,
// so that a parenthesis behind it may be escaped. In any other target the
// backslash may be the end of a path, as in `[a](C:\dir\)`.
func startsEscapes(rest string, noSpoiler bool) bool {
	return noSpoiler && strings.HasPrefix(rest, "://")
}

// escapedInURL reports whether the ")" at idx is escaped in a target that
// inURL says is a URL by then.
func escapedInURL(text string, idx int, inURL bool) bool {
	if !inURL {
		return false
	}

	return escaped(text, idx)
}

// escaped reports whether a backslash escapes the character at idx.
func escaped(text string, idx int) bool {
	before := text[:idx]

	return (len(before)-len(strings.TrimRight(before, `\`)))%2 == 1
}

// leavesTarget reports whether rest, which follows a possible end of a
// link target, starts with something that belongs to the text after it.
// Stopping at the next target also keeps a run of targets whose parentheses
// do not balance from each being searched to the end of the text.
func leavesTarget(rest string) bool {
	return strings.IndexByte(" \t\n", rest[0]) != -1 ||
		strings.HasPrefix(rest, "](") || strings.HasPrefix(rest, string(preHolder))
}

// skipVerbatim returns the position after the escape, code span, run of
// backticks that opens none, or autolink that starts at pos, or pos when
// none does. It must recognise the same spans parseInline does, or a bracket
// would count here and be literal there.
func skipVerbatim(text string, pos int, read *reading) int {
	switch text[pos] {
	case '\\':
		return min(pos+len(`\x`), len(text))
	case markerCode[0]:
		if read.noSpoiler {
			return read.codeEnd(text, pos)
		}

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

// codeSpanAt returns the text of the code span that opens at pos and the
// position after it. The span ends at the next run of as many backticks
// (CommonMark §6.1). When there is none, the text is empty and the position
// is the one after the run, which is literal as a whole.
//
// In a span of single backticks a backslash keeps the next one from ending
// it, unlike in CommonMark.
//
//nolint:gocritic // unnamedResult conflicts with nonamedreturns linter.
func codeSpanAt(text string, pos int) (string, int) {
	run := runLength(text[pos:])
	start := pos + run

	for idx := start; idx < len(text); {
		switch {
		case text[idx] == '\\' && run == 1:
			idx += len(`\x`)
		case text[idx] != markerCode[0]:
			idx++
		case runLength(text[idx:]) != run:
			idx += runLength(text[idx:])
		default:
			return trimCodeSpan(text[start:idx], run), idx + run
		}
	}

	return "", start
}

// trimCodeSpan drops the space on each side that lets a span begin or end
// with a backtick. One written with single backticks holds none, so its
// spaces stay.
func trimCodeSpan(inner string, run int) string {
	if run == 1 || strings.Trim(inner, " ") == "" ||
		!strings.HasPrefix(inner, " ") || !strings.HasSuffix(inner, " ") {
		return inner
	}

	return inner[1 : len(inner)-1]
}

// writeCodeSpan writes the code span at pos, or the backticks that open
// none, and returns the position after it.
func writeCodeSpan(text string, pos int, result *strings.Builder, entities *[]rawEntity) int {
	inner, end := codeSpanAt(text, pos)
	if inner == "" {
		result.WriteString(text[pos:end])

		return end
	}

	*entities = append(*entities, rawEntity{
		start: utf16Len(result.String()), length: utf16Len(inner), kind: EntityTypeCode,
	})

	result.WriteString(inner)

	return end
}

// linkRefusal returns the mark for a link around a custom emoji, or to one,
// and "" for any other.
func linkRefusal(link bracketLink) string {
	switch {
	case link.holdsEmoji:
		return kindCustomEmojiInLink
	case strings.HasPrefix(link.target, customEmojiURL):
		return kindCustomEmojiNotImage
	default:
		return ""
	}
}

// tryLink attempts to parse a [text](url) link at position. A link around
// a custom emoji, or to one, is left unparsed and marked for
// ValidateMarkdown. One with no text has nothing to click and is left as
// written.
//
//nolint:gocritic // unnamedResult conflicts with nonamedreturns linter.
func tryLink(
	text string, pos int, read *reading,
	result *strings.Builder, entities *[]rawEntity,
) (bool, int) {
	if text[pos] != '[' {
		return false, pos
	}

	link, ok := read.bracketLink(text, pos)
	if !ok {
		return false, pos
	}

	start := utf16Len(result.String())

	if refusal := linkRefusal(link); refusal != "" {
		*entities = append(*entities, rawEntity{start: start, kind: refusal, extra: link.target})

		// skipLink steps over the link, so nothing in it may be parsed: each
		// marker there would search the rest of the text for its other half.
		if read.noSpoiler {
			result.WriteString(text[pos:link.end])

			return true, link.end
		}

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

	plain, inner := parseLinkText(link.text)

	shiftEntities(inner, start)
	result.WriteString(plain)

	*entities = append(append(*entities, inner...), rawEntity{
		start: start, length: utf16Len(plain),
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
	text string, pos int, read *reading,
	result *strings.Builder, entities *[]rawEntity,
) (bool, int) {
	if !strings.HasPrefix(text[pos:], customEmojiOpen) {
		return false, pos
	}

	link, ok := read.bracketLink(text, pos+len("!"))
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

	return isEmoji(sent)
}

// isEmoji is maybeEmoji for a text without escapes.
func isEmoji(sent string) bool {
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

// inWord reports whether char is part of a word in any script. A combining
// mark is, except for the variation selector that ends an emoji.
func inWord(char rune) bool {
	return unicode.In(char, unicode.L, unicode.N, unicode.Mn, unicode.Mc) && !unicode.Is(unicode.Variation_Selector, char)
}

// isAlphanumeric reports whether the byte is an ASCII letter or digit.
func isAlphanumeric(b byte) bool {
	return b < utf8.RuneSelf && inWord(rune(b))
}

// opensInWord reports whether the marker at pos is an underscore that
// opens nothing because it follows a word (CommonMark §6.2; asterisks work
// anywhere). With noSpoiler the whole run of underscores counts, in any
// script; without it, a single underscore after an ASCII letter or digit.
func opensInWord(text string, pos int, marker inlineMarker, noSpoiler bool) bool {
	if !noSpoiler {
		return marker.open == markerItalicUnderline && pos > 0 && isAlphanumeric(text[pos-1])
	}

	char, _ := utf8.DecodeLastRuneInString(strings.TrimRight(text[:pos], markerItalicUnderline))

	return marker.open[0] == markerItalicUnderline[0] && inWord(char)
}

// closesInWord is opensInWord for the marker that ends at end and closes
// nothing because a word follows.
func closesInWord(text string, end int, marker inlineMarker, noSpoiler bool) bool {
	if !noSpoiler {
		return marker.open == markerItalicUnderline && end < len(text) && isAlphanumeric(text[end])
	}

	char, _ := utf8.DecodeRuneInString(strings.TrimLeft(text[end:], markerItalicUnderline))

	return marker.open[0] == markerItalicUnderline[0] && inWord(char)
}

// blank is the shortest run of underscores read as a blank to fill in and
// not as markers.
const blank = "____"

// inBlank reports whether the byte at pos is part of a blank. It looks only
// at the bytes less than len(blank) away: any blank among them covers pos.
func inBlank(text string, pos int) bool {
	return strings.Contains(text[max(0, pos-len(blank)+1):min(len(text), pos+len(blank))], blank)
}

// tryMarker attempts to match an inline marker at position.
//
//nolint:gocritic // unnamedResult conflicts with nonamedreturns linter.
func tryMarker(
	text string, pos int, read *reading,
	result *strings.Builder, entities *[]rawEntity,
) (bool, int) {
	if read.noSpoiler && text[pos] == markerCode[0] {
		return true, writeCodeSpan(text, pos, result, entities)
	}

	for _, marker := range getInlineMarkers() {
		if !strings.HasPrefix(text[pos:], marker.open) {
			continue
		}

		if (read.noSpoiler && inBlank(text, pos)) || opensInWord(text, pos, marker, read.noSpoiler) {
			continue
		}

		endPos := matchMarker(text, pos, marker, read, result, entities)
		if endPos > pos {
			return true, endPos
		}
	}

	return false, pos
}

// matchMarker finds closing marker and builds the entity.
func matchMarker(
	text string, pos int, marker inlineMarker, read *reading,
	result *strings.Builder, entities *[]rawEntity,
) int {
	after := text[pos+len(marker.open):]

	closeIdx := findClose(after, marker.close)
	if read.noSpoiler {
		closeIdx = findPairClose(after, marker.close, read)
	}

	if closeIdx == -1 {
		return pos
	}

	endPos := pos + len(marker.open) + closeIdx + len(marker.close)

	// The two halves of "__" enclose nothing, so there is no word to keep.
	// Before an ASCII letter or digit the first half is still refused: that lets
	// the second one open the italic of "__a_".
	if closesInWord(text, endPos, marker, read.noSpoiler && closeIdx > 0) || !read.pairs(text, pos, endPos, marker) {
		return pos
	}

	// Nothing to format: usually half of a doubled marker that has no
	// pair, as in "2 ** 3".
	if closeIdx == 0 {
		result.WriteString(marker.open + marker.close)

		return endPos
	}

	inner := after[:closeIdx]
	start := utf16Len(result.String())

	writeMarkerContent(inner, marker, start, read.inside(len(after)-closeIdx), result, entities)

	length := utf16Len(result.String()) - start
	*entities = append(*entities, rawEntity{
		start: start, length: length, kind: marker.kind,
	})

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
	inner string, marker inlineMarker, start int, read *reading,
	result *strings.Builder, entities *[]rawEntity,
) {
	if marker.kind == EntityTypeCode {
		result.WriteString(inner)

		return
	}

	innerPlain, innerEnts := parseInline(inner, read)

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

// findPairClose is findClose for a marker other than a backtick. It steps
// over code spans, links and, for a single marker, over doubled pairs, so
// that a closing marker is not taken from inside one of them.
func findPairClose(text, marker string, read *reading) int {
	pos := 0
	for pos < len(text) {
		next := skipVerbatim(text, pos, read)
		if next == pos {
			next = skipLink(text, pos, read)
		}

		if next == pos && len(marker) == 1 {
			next = skipDoubledPair(text, pos, marker+marker, read)
		}

		if next > pos {
			pos = next

			continue
		}

		if strings.HasPrefix(text[pos:], marker) {
			return pos
		}

		pos++
	}

	return -1
}

// pairs reports whether the marker at both ends of text[pos:end] may format
// what stands between them. In the text of a link both ends have to flank it,
// so that "2 * 3 * 4" keeps its asterisks. As in CommonMark §6.2 the whole run
// a marker is part of counts: half of the "**" in "v2**(beta)**" flanks no more
// than all of it, and by the rule of three the runs in "2*a**b" are no pair.
func (read *reading) pairs(text string, pos, end int, marker inlineMarker) bool {
	if !read.linkText {
		return true
	}

	if !read.opening.holds(pos) {
		read.opening = markerRunAround(text, pos, marker.open[:1])
	}

	if !read.closing.holds(end - 1) {
		read.closing = markerRunAround(text, end-1, marker.open[:1])
	}

	opening, closing := read.opening, read.closing

	if !flanks(opening.after, opening.before) || !flanks(closing.before, closing.after) {
		return false
	}

	return (!opening.inside() && !closing.inside()) || (opening.length()+closing.length())%3 != 0 || opening.length()%3 == 0
}

// markerRun is an unbroken run of one marker character, none of them escaped,
// with its bounds and its neighbors.
// utf8.RuneError stands for the edge of the text, where the bracket of the link
// or another marker is. It is a symbol, so flanks takes it for punctuation too.
type markerRun struct {
	before, after rune
	start, end    int
}

func (run markerRun) holds(pos int) bool {
	return run.start <= pos && pos < run.end
}

func (run markerRun) length() int {
	return run.end - run.start
}

func markerRunAround(text string, pos int, char string) markerRun {
	left := strings.TrimRight(text[:pos], char)
	if len(left) < pos && escaped(text, len(left)) {
		left = text[:len(left)+1]
	}

	right := strings.TrimLeft(text[pos:], char)

	before, _ := utf8.DecodeLastRuneInString(left)
	after, _ := utf8.DecodeRuneInString(right)

	return markerRun{before: before, after: after, start: len(left), end: len(text) - len(right)}
}

// inside reports whether the run could both open and close.
func (run markerRun) inside() bool {
	return flanks(run.after, run.before) && flanks(run.before, run.after)
}

// skipLink returns the position after the link or custom emoji whose
// opening bracket is at pos, or pos when none is there or a code block
// stands in its target. A backtick in a target would otherwise be taken for
// the start of a code span that hides the closing marker. A link that holds a
// custom emoji is passed over too, so that tryLink reaches it and marks it to
// be refused. The text of a link holds none.
func skipLink(text string, pos int, read *reading) int {
	if read.linkText || text[pos] != '[' {
		return pos
	}

	link, ok := read.bracketLink(text, pos)
	if !ok || (link.text != "" && strings.ContainsRune(link.target, preHolder)) {
		return pos
	}

	return link.end
}

// skipDoubledPair returns the position after the pair of doubled markers
// that opens at pos, or pos when none does. Both halves have to flank the
// text between them as in CommonMark §6.2, or the "**" in "*Note**: x"
// could not close the italic. A run of three is left out: matchMarker does
// not read "***b***" as two pairs.
func skipDoubledPair(text string, pos int, doubled string, read *reading) int {
	if !strings.HasPrefix(text[pos:], doubled) || strings.HasPrefix(text[pos:], doubled+doubled[:1]) {
		return pos
	}

	start := pos + len(doubled)

	length := findPairClose(text[start:], doubled, read)
	if length <= 0 {
		return pos
	}

	closing := start + length
	end := closing + len(doubled)

	before, _ := utf8.DecodeLastRuneInString(text[:pos])
	first, _ := utf8.DecodeRuneInString(text[start:])
	last, _ := utf8.DecodeLastRuneInString(text[:closing])
	after, _ := utf8.DecodeRuneInString(text[end:])

	inWords := doubled == markerUnderlineStrong && (inWord(before) || inWord(after))
	if inWords || !flanks(first, before) || !flanks(last, after) {
		return pos
	}

	return end
}

// flanks reports whether a marker between the two characters may belong to
// the inner one. utf8.RuneError stands for the edge of the text.
func flanks(inner, outer rune) bool {
	switch {
	case unicode.IsSpace(inner):
		return false
	case unicode.IsPunct(inner) || unicode.IsSymbol(inner):
		return outer == utf8.RuneError || unicode.IsSpace(outer) || unicode.IsPunct(outer) || unicode.IsSymbol(outer)
	default:
		return true
	}
}

// shiftEntities adds an offset to all entity start positions.
func shiftEntities(entities []rawEntity, offset int) {
	for idx := range entities {
		entities[idx].start += offset
	}
}

// bulletHolder stands in for an asterisk that is a list marker while the
// inline pass runs, so that no emphasis opens or closes on it. It is a
// noncharacter like preHolder, and as wide as the asterisk in UTF-16.
const bulletHolder = '\uFDD1'

// bulletPrefix matches the list markers a line begins with, behind any
// indentation and quote prefixes. Items can nest on one line ("- * a"), and
// an empty one is a marker at the end of its line.
//
//nolint:gochecknoglobals // compiled once, not for every message.
var bulletPrefix = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`(?m)^[ \t>]*(?:(?:[-+*]|\d{1,9}[.)])(?:[ \t]+|$))+`)
})

func holdBullets(text string) string {
	return bulletPrefix().ReplaceAllStringFunc(text, func(prefix string) string {
		return strings.ReplaceAll(prefix, markerItalicAsterisk, string(bulletHolder))
	})
}

func releaseBullets(text string) string {
	return strings.ReplaceAll(text, string(bulletHolder), markerItalicAsterisk)
}
