package telegram

import (
	"bytes"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/tg"
)

// rawEntity holds parsed entity data before conversion to Telegram types.
type rawEntity struct {
	start  int
	length int
	kind   string
	extra  string
}

// codeBlock holds the body and language of a fenced block pulled out
// during extractCodeBlocks for later re-insertion by substituteCodeBlocks.
type codeBlock struct {
	body string
	lang string
}

// preHolder is the internal placeholder rune that stands in for a fenced
// code block while the other markdown passes run. U+FDD0 is a permanent
// Unicode noncharacter ("not intended for interchange") so it will never
// appear in legitimate user input; sanitizePlaceholders strips it anyway.
const preHolder = '\uFDD0'

// ParseMarkdown converts Markdown text to plain text and Telegram entities.
//
// Pipeline: fenced blocks are replaced with a single-rune placeholder first.
// Inline markers are resolved next, so every inline-entity offset lives in
// the cleaned UTF-16 space (no backticks, asterisks, etc., absorbed into the
// count). extractBlockquotes then runs against that text — crucially before
// removeEscapes, so a backslash-escaped "\> literal" line still begins with
// "\" rather than ">", and is not promoted to a blockquote. extractBlockquotes
// also rebases every existing entity onto the post-strip space: entities that
// follow a "> " prefix have their start shifted left by 2 UTF-16 units, and
// entities whose range straddles a "> " prefix (e.g. **bold spanning across
// a quoted line**) have their length shrunk by the same amount per stripped
// prefix. removeEscapes then strips the backslashes and remaps offsets, and
// substituteCodeBlocks splices the saved fenced bodies back in, emitting pre
// entities with offsets taken from the final builder state.
func ParseMarkdown(text string) (string, []tg.MessageEntityClass) {
	plain, entities := parseMarkdown(text)

	return plain, toTelegramEntities(entities)
}

// ErrCustomEmojiID is returned for a tg://emoji target whose id is not a
// custom emoji document id.
var ErrCustomEmojiID = errors.New(
	"custom emoji id must be a positive decimal document id, as in ![\U0001F642](tg://emoji?id=5384247740446315685)",
)

// ErrCustomEmojiPlaceholder is returned for a custom emoji whose
// placeholder holds text or markup instead of an emoji.
var ErrCustomEmojiPlaceholder = errors.New(
	"custom emoji placeholder must be exactly one emoji, as in ![\U0001F642](tg://emoji?id=5384247740446315685): " +
		"Telegram drops the custom emoji from any other text and sends that text alone",
)

// ErrCustomEmojiInLink is returned for a link whose text holds a custom
// emoji: the Bot API's list of entities that may nest leaves out both.
var ErrCustomEmojiInLink = errors.New(
	"a custom emoji cannot be part of a link text: put it before or after the link",
)

// ErrCustomEmojiNotImage is returned for a link to tg://emoji, which only
// means something as the target of an image.
var ErrCustomEmojiNotImage = errors.New(
	"a tg://emoji target needs the image form ![\U0001F642](tg://emoji?id=5384247740446315685); " +
		"to send the characters literally, escape the bracket: !\\[",
)

// MaxMarkdownSource is the longest source ValidateMarkdown accepts, in
// characters, and ParseText in the html and markdownv2 modes. Telegram's own
// limit counts the text without its markup, so a valid message may have a
// longer source; this one bounds the work, since matching the brackets of
// commonmark takes quadratic time in the worst case.
const MaxMarkdownSource = 4 * messageLengthFastPath

// ErrMarkdownTooLong is returned for a source over MaxMarkdownSource.
var ErrMarkdownTooLong = errors.New(
	"the source is too long to parse: split the text into several messages",
)

// ValidateMarkdown reports markup ParseMarkdown recognises but cannot
// turn into an entity, code inside a spoiler, which Telegram would show,
// spoiler markers that do not pair for certain, and [text](url) links with an
// "@" before the first "/", "?" or "#" of their target; an autolink is not
// checked for one. ParseMarkdown itself never fails and leaves what it cannot
// read as text, a spoiler with markers that do not pair included, so a caller
// checks here before it sends. It also refuses a source too long to parse in
// reasonable time.
func ValidateMarkdown(text string) error {
	err := checkSourceLength(text)
	if err != nil {
		return err
	}

	return checkEntities(parseMarkdown(text))
}

// checkEntities returns a mistake among what parseMarkdown found, or nil.
func checkEntities(plain string, entities []rawEntity) error {
	for _, ent := range entities {
		switch ent.kind {
		case EntityTypeTextURL:
			if _, _, ok := cutLogin(ent.extra); ok {
				return errors.Errorf("the link target %.100q is not usable: "+loginAdvice, ent.extra)
			}
		case kindCustomEmojiBadID:
			return errors.Wrapf(ErrCustomEmojiID, "tg://emoji?id=%s", ent.extra)
		case kindCustomEmojiBadAlt:
			return errors.Wrapf(ErrCustomEmojiPlaceholder, "tg://emoji?id=%s", ent.extra)
		case kindCustomEmojiInLink:
			return errors.Wrapf(ErrCustomEmojiInLink, "link to %s", ent.extra)
		case kindCustomEmojiNotImage:
			return errors.Wrap(ErrCustomEmojiNotImage, ent.extra)
		case kindUnclearBars:
			return errors.Errorf("it is not certain which || of %.100q hide text: write a spoiler as ||text|| with no blank inside "+
				`the bars and no word right outside, every other || as \|\|, or use parseMode html or markdownv2, `+
				"where the marks cannot be mistaken", ent.extra)
		}
	}

	return checkSpoilers(plain, entities)
}

// checkSpoilers refuses code inside a spoiler. The spoiler can also be one that
// two || meant as text have made, hence the advice to escape them.
func checkSpoilers(plain string, entities []rawEntity) error {
	for _, code := range entities {
		end := code.start + code.length

		if !isCode(code.kind) || code.length == 0 || !slices.ContainsFunc(entities, func(ent rawEntity) bool {
			return ent.kind == EntityTypeSpoiler && ent.start < end && code.start < ent.start+ent.length
		}) {
			continue
		}

		shown := string(utf16.Decode(utf16.Encode([]rune(plain))[code.start:end]))

		return errors.Errorf("the code %.100q "+spoilerShowsIt+`, and a || that hides nothing as \|\|`, shown)
	}

	return nil
}

// parseMarkdown runs the pipeline ParseMarkdown documents and stops short
// of converting the entities.
func parseMarkdown(text string) (string, []rawEntity) {
	// Stray bytes could join into another character, a placeholder even, once
	// the markers between them are gone.
	text = strings.ToValidUTF8(text, string(utf8.RuneError))
	text = strings.ReplaceAll(sanitizePlaceholders(text), "\r\n", "\n")

	plain, blocks := extractCodeBlocks(text)
	plain, blocks = extractIndentedCodeBlocks(plain, blocks)

	var entities []rawEntity

	plain, entities = extractInlineEntities(plain, entities)
	plain, entities = extractBlockquotes(plain, entities)
	plain, entities = removeEscapes(plain, entities)

	return substituteCodeBlocks(plain, entities, blocks)
}

// sanitizePlaceholders removes any stray preHolder and bulletHolder runes
// from user input, so that they are not taken for real fenced blocks or
// list markers.
func sanitizePlaceholders(text string) string {
	return strings.NewReplacer(string(preHolder), "", string(bulletHolder), "").Replace(text)
}

// utf16Len returns the number of UTF-16 code units in a string.
func utf16Len(str string) int {
	return len(utf16.Encode([]rune(str)))
}

// extractCodeBlocks finds fenced code blocks and replaces each with a single
// placeholder rune. Body and language are stored in order for substitution
// later, after all other passes finish mutating the text. Both backtick
// (```) and tilde (~~~) fences are recognised per CommonMark §4.5; the
// closing fence is a run of the SAME character at least as long as the
// opening one, so a longer fence can hold a shorter one as code.
func extractCodeBlocks(text string) (string, []codeBlock) {
	var result bytes.Buffer

	var blocks []codeBlock

	for {
		idx, fence := findOpenFence(text)
		if idx == -1 {
			break
		}

		closeIdx, inner := findCodeBlockEnd(text, idx, fence)
		if closeIdx == -1 {
			// Unclosed fence: write everything up through this opener as
			// literal and resume scanning past it. Without this, a later
			// well-formed fence of either kind would never be extracted.
			result.WriteString(text[:idx+len(fence)])
			text = text[idx+len(fence):]

			continue
		}

		result.WriteString(text[:idx])

		line := string(result.Bytes()[bytes.LastIndexByte(result.Bytes(), '\n')+1:])
		if strings.HasPrefix(line, ">") {
			inner = stripBlockQuotePrefixes(inner)
		}

		before := parseQuoteLines([]string{line})[0].text

		indent := fenceIndent(before)
		if indent == before {
			result.Truncate(result.Len() - len(indent))
		}

		inner = stripFenceIndent(inner, indent)

		result.WriteRune(preHolder)

		lang, body := splitCodeBlock(inner)
		blocks = append(blocks, codeBlock{body: body, lang: lang})

		text = text[closeIdx:]
	}

	result.WriteString(text)

	return result.String(), blocks
}

// indentedCodePrefix is the leading whitespace that marks an indented
// code block per CommonMark §4.4. Tab indentation is intentionally not
// supported here — fall back to backtick or tilde fences for tabbed code.
const indentedCodePrefix = "    "

// extractIndentedCodeBlocks pulls out runs of 4-space-indented lines that
// follow a blank line (or start-of-text) and replaces each run with one
// preHolder placeholder, exactly like extractCodeBlocks does for fenced
// blocks. CommonMark §4.4: indented code blocks have no language hint and
// their leading 4-space prefix is stripped from every line.
//
// This pass must run before extractInlineEntities and extractBlockquotes
// so that quoted lines like ">     code" (4 spaces of leading content
// AFTER the ">") are not mistaken for indented code.
//
// fenced holds the blocks whose placeholders are already in text. The
// result merges both kinds in the order of their placeholders, which is
// how substituteCodeBlocks pairs them.
func extractIndentedCodeBlocks(text string, fenced []codeBlock) (string, []codeBlock) {
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	blocks := make([]codeBlock, 0, len(fenced))
	prevBlank := true

	for idx := 0; idx < len(lines); idx++ {
		line := lines[idx]

		if !startsIndentedBlock(line, prevBlank) {
			passed := strings.Count(line, string(preHolder))
			blocks = append(blocks, fenced[:passed]...)
			fenced = fenced[passed:]

			out = append(out, line)
			prevBlank = strings.TrimSpace(line) == ""

			continue
		}

		bodyLines := []string{line[len(indentedCodePrefix):]}

		for idx+1 < len(lines) && isIndentedCode(lines[idx+1]) {
			idx++
			bodyLines = append(bodyLines, lines[idx][len(indentedCodePrefix):])
		}

		out = append(out, string(preHolder))
		blocks = append(blocks, codeBlock{
			body: strings.Join(bodyLines, "\n"),
			lang: "",
		})
		prevBlank = false
	}

	return strings.Join(out, "\n"), blocks
}

// startsIndentedBlock reports whether the line opens a new indented code
// block — it must be an indented code line, contain non-whitespace beyond
// the prefix, and follow a blank line (or be the first line of the document).
func startsIndentedBlock(line string, prevBlank bool) bool {
	return prevBlank && isIndentedCode(line) && strings.TrimSpace(line) != ""
}

// isIndentedCode reports whether the line has the 4-space prefix. One that
// holds a fenced block does not count: its placeholder would end up inside
// the body of another block, where nothing replaces it.
func isIndentedCode(line string) bool {
	return strings.HasPrefix(line, indentedCodePrefix) && !strings.ContainsRune(line, preHolder)
}

// findOpenFence returns the index of the first opening code fence in text,
// plus the fence itself: the whole run of backticks or tildes.
//
//nolint:gocritic // unnamedResult conflicts with nonamedreturns linter.
func findOpenFence(text string) (int, string) {
	backtick := strings.Index(text, fenceBacktick)
	tilde := strings.Index(text, fenceTilde)

	idx := backtick
	if idx == -1 || (tilde != -1 && tilde < idx) {
		idx = tilde
	}

	if idx == -1 {
		return -1, ""
	}

	return idx, text[idx : idx+runLength(text[idx:])]
}

// runLength returns how many times the first byte of text repeats at its
// start.
func runLength(text string) int {
	return len(text) - len(strings.TrimLeft(text, text[:1]))
}

// substituteCodeBlocks walks text, replacing each preHolder rune with the
// corresponding saved body. It emits one rawEntity per block with its offset
// taken from the final builder state, and adjusts every previously-parsed
// entity so that it keeps pointing at the right slice.
func substituteCodeBlocks(
	text string, entities []rawEntity, blocks []codeBlock,
) (string, []rawEntity) {
	if len(blocks) == 0 {
		return text, entities
	}

	var result strings.Builder

	out := append([]rawEntity{}, entities...)
	blockIdx := 0

	for _, runeValue := range text {
		if runeValue != preHolder {
			result.WriteRune(runeValue)

			continue
		}

		start := utf16Len(result.String())
		body := blocks[blockIdx].body
		bodyLen := utf16Len(body)

		result.WriteString(body)

		makeRoom(out, start, bodyLen-1)

		out = append(out, rawEntity{
			start:  start,
			length: bodyLen,
			kind:   EntityTypePre,
			extra:  blocks[blockIdx].lang,
		})

		blockIdx++
	}

	return result.String(), out
}

// makeRoom adjusts the entities for a one-unit placeholder at pos that
// grew by delta: one that starts later moves, one that covers the
// placeholder grows with it.
func makeRoom(entities []rawEntity, pos, delta int) {
	for idx := range entities {
		ent := &entities[idx]

		switch {
		case ent.start > pos:
			ent.start += delta
		case ent.start+ent.length > pos:
			ent.length += delta
		}
	}
}

// Code-fence markers per CommonMark §4.5.
const (
	fenceBacktick = "```"
	fenceTilde    = "~~~"
)

// findCodeBlockEnd locates the closing fence matching the supplied opener
// and returns the position after it and what stands between the two.
//
//nolint:gocritic // unnamedResult conflicts with nonamedreturns linter.
func findCodeBlockEnd(
	text string, idx int, fence string,
) (int, string) {
	start := idx + len(fence)

	closePos := strings.Index(text[start:], fence)
	if closePos == -1 {
		return -1, ""
	}

	end := start + closePos

	return end + runLength(text[end:]), text[start:end]
}

// stripBlockQuotePrefixes removes the quote prefixes from what stands
// between the fences of a block opened inside a quote. The first line that
// has none ends the quote, as in CommonMark §5.1, so a ">" further down is
// code, unless only whitespace stands between it and the closing fence.
func stripBlockQuotePrefixes(inner string) string {
	lines := strings.Split(inner, "\n")
	parsed := parseQuoteLines(lines[1:])
	inQuote := true

	for idx, line := range parsed {
		inQuote = inQuote && line.isQuote

		if inQuote || (idx == len(parsed)-1 && strings.Trim(line.text, " \t") == "") {
			lines[idx+1] = line.text
		}
	}

	return strings.Join(lines, "\n")
}

// listMarkers matches the start of a list item, or of nested ones that
// open on the same line. A tab is left out: its width depends on where it
// stands.
//
//nolint:gochecknoglobals // compiled once, not for every fenced block.
var listMarkers = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^ *(?:(?:[-+*]|\d{1,9}[.)]) +)+$`)
})

// fenceIndent returns the indentation of a fence that before precedes on
// its line, quote prefix aside. Whitespace is the indentation itself, and
// list markers count as spaces, since the item's lines are aligned with
// the text after them. A fence behind anything else has none.
func fenceIndent(before string) string {
	if strings.Trim(before, " \t") == "" {
		return before
	}

	if listMarkers().MatchString(before) {
		return strings.Repeat(" ", len(before))
	}

	return ""
}

// stripFenceIndent removes the opening fence's indentation from the lines
// between the fences, or as much of it as a line has (CommonMark §4.5),
// and whatever whitespace the closing fence is indented by.
func stripFenceIndent(inner, indent string) string {
	lines := strings.Split(inner, "\n")
	last := len(lines) - 1

	for idx := 1; idx <= last; idx++ {
		shared := 0
		for shared < min(len(indent), len(lines[idx])) && lines[idx][shared] == indent[shared] {
			shared++
		}

		lines[idx] = lines[idx][shared:]
	}

	if last > 0 && strings.Trim(lines[last], " \t") == "" {
		lines[last] = ""
	}

	return strings.Join(lines, "\n")
}

// splitCodeBlock separates language hint from code body.
//
//nolint:gocritic // unnamedResult conflicts with nonamedreturns linter.
func splitCodeBlock(inner string) (string, string) {
	before, after, found := strings.Cut(inner, "\n")
	if !found {
		return "", inner
	}

	lang := strings.TrimSpace(before)
	body := strings.TrimSuffix(after, "\n")

	return lang, body
}

// blockquoteLine represents a parsed line with optional blockquote prefix.
// stripLen records the UTF-16 length of the consumed prefix marker — 2 for
// the canonical "> " form, 1 for a bare ">" continuation line (CommonMark
// §5.1), and 0 for non-quote lines.
type blockquoteLine struct {
	text     string
	isQuote  bool
	stripLen int
}

// stripRange describes a single removed quote-prefix span in the pre-strip
// UTF-16 coordinate system: [start, start+length).
type stripRange struct {
	start  int
	length int
}

// extractBlockquotes processes ">"-prefixed lines. Existing entities come in
// already remapped onto the cleaned text from the inline pass; this pass
// strips the prefixes, merges consecutive quoted lines into one entity per
// run (per CommonMark §5.1: a bare ">" continues the same blockquote), and
// shifts prior entities to account for the removed UTF-16 units. A ">" that
// an entity begins with stood behind its marker and is not a prefix.
func extractBlockquotes(
	text string, existing []rawEntity,
) (string, []rawEntity) {
	lines := strings.Split(text, "\n")
	parsed := parseQuoteLines(lines)

	verbatim := make(map[int]bool)

	for _, ent := range existing {
		if ent.length > 0 {
			verbatim[ent.start] = true
		}
	}

	offset := 0

	for idx, line := range lines {
		if verbatim[offset] {
			parsed[idx] = blockquoteLine{text: line}
		}

		offset += utf16Len(line) + 1
	}

	return buildBlockquoteResult(parsed, existing)
}

// parseQuoteLines classifies each line. Recognised quote forms (CommonMark
// §5.1: the space after `>` is optional):
//   - "> X..."  → quote line, stripLen=2 (the marker plus its single space)
//   - ">X..."   → quote line, stripLen=1 (bare marker, no space)
//   - ">"        → empty continuation line, stripLen=1
//
// Anything else is plain text. The escaped form "\>" is not handled here —
// the leading backslash prevents the prefix match and the escape is removed
// in a later pass.
func parseQuoteLines(lines []string) []blockquoteLine {
	parsed := make([]blockquoteLine, len(lines))

	for idx, line := range lines {
		switch {
		case strings.HasPrefix(line, "> "):
			parsed[idx] = blockquoteLine{
				text: line[2:], isQuote: true, stripLen: 2,
			}
		case strings.HasPrefix(line, ">"):
			parsed[idx] = blockquoteLine{
				text: line[1:], isQuote: true, stripLen: 1,
			}
		default:
			parsed[idx] = blockquoteLine{
				text: line, isQuote: false,
			}
		}
	}

	return parsed
}

// blockquoteState carries the running data while we walk the parsed lines
// in buildBlockquoteResult. runStart is the cleaned-text UTF-16 offset where
// the current quoted run began, or -1 when no run is open.
type blockquoteState struct {
	out         strings.Builder
	stripRanges []stripRange
	entities    []rawEntity
	oldOffset   int
	runStart    int
}

// closeRun emits one blockquote entity for the open run (if any) covering
// [runStart, end), then resets runStart. Zero-length spans are dropped:
// Telegram MTProto rejects length=0 entities.
func (state *blockquoteState) closeRun(end int) {
	if state.runStart < 0 {
		return
	}

	if end > state.runStart {
		state.entities = append(state.entities, rawEntity{
			start: state.runStart, length: end - state.runStart, kind: EntityTypeBlockquote,
		})
	}

	state.runStart = -1
}

// appendInterLineNewline writes the '\n' that joins the previous line to the
// current one, after first closing any open run that won't continue.
func (state *blockquoteState) appendInterLineNewline(currentIsQuote bool) {
	if !currentIsQuote && state.runStart >= 0 {
		state.closeRun(utf16Len(state.out.String()))
	}

	state.out.WriteByte('\n')
	state.oldOffset++
}

// appendLine writes one parsed line's content and tracks strip ranges. For
// quote lines it opens a run if none is open and records the stripped prefix.
func (state *blockquoteState) appendLine(line blockquoteLine) {
	if line.isQuote {
		if state.runStart < 0 {
			state.runStart = utf16Len(state.out.String())
		}

		state.stripRanges = append(state.stripRanges, stripRange{
			start: state.oldOffset, length: line.stripLen,
		})
	}

	state.out.WriteString(line.text)
	state.oldOffset += line.stripLen + utf16Len(line.text)
}

// buildBlockquoteResult assembles plain text, emits one blockquote entity
// per consecutive run of quoted lines (so "> A\n>\n> B" is ONE entity, not
// two), and rebases existing entities to account for stripped prefixes.
// Zero-length runs (a single bare ">" on its own with no quoted neighbours,
// or "> " producing only an empty content line) emit no entity — Telegram
// MTProto rejects length=0 entities.
func buildBlockquoteResult(
	parsed []blockquoteLine, existing []rawEntity,
) (string, []rawEntity) {
	state := blockquoteState{
		stripRanges: make([]stripRange, 0, len(parsed)),
		entities:    make([]rawEntity, 0),
		runStart:    -1,
	}

	for idx, line := range parsed {
		if idx > 0 {
			state.appendInterLineNewline(line.isQuote)
		}

		state.appendLine(line)
	}

	state.closeRun(utf16Len(state.out.String()))

	adjusted := shiftForStrippedQuotes(existing, state.stripRanges)

	return state.out.String(), append(adjusted, state.entities...)
}

// shiftForStrippedQuotes returns existing entities rebased onto the
// post-strip UTF-16 space. For each strip range and each entity range:
//   - units of the strip range lying before the entity move start left;
//   - units of the strip range lying inside the entity shrink length.
//
// Strip ranges have variable length: 2 for a canonical "> " prefix, 1 for a
// bare ">" continuation line. The same arithmetic handles both, plus
// partial-overlap cases (e.g. bold ending exactly on the ">" of a "> ").
func shiftForStrippedQuotes(
	existing []rawEntity, stripRanges []stripRange,
) []rawEntity {
	if len(existing) == 0 || len(stripRanges) == 0 {
		return append([]rawEntity{}, existing...)
	}

	out := make([]rawEntity, len(existing))
	copy(out, existing)

	for idx := range out {
		out[idx] = remapForStrips(out[idx], stripRanges)
	}

	return out
}

// remapForStrips applies the start/length adjustment for one entity.
func remapForStrips(ent rawEntity, stripRanges []stripRange) rawEntity {
	startShift := 0
	lengthShift := 0
	end := ent.start + ent.length

	for _, sr := range stripRanges {
		spEnd := sr.start + sr.length
		startShift += rangeOverlap(sr.start, spEnd, 0, ent.start)
		lengthShift += rangeOverlap(sr.start, spEnd, ent.start, end)
	}

	ent.start -= startShift
	ent.length -= lengthShift

	return ent
}

// rangeOverlap returns the length of [aStart,aEnd) ∩ [bStart,bEnd). Returns
// 0 when either input is empty or the ranges do not overlap.
func rangeOverlap(aStart, aEnd, bStart, bEnd int) int {
	lower := max(aStart, bStart)
	upper := min(aEnd, bEnd)

	if upper <= lower {
		return 0
	}

	return upper - lower
}
