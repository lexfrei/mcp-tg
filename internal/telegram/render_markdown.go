package telegram

import (
	"bytes"
	"cmp"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// RenderMarkdown is the reverse of ParseMarkdown: it writes text and its
// formatting as commonmark source that parses back to exactly the same text
// and formatting. It reports false when it has no such source, because the
// dialect cannot express the formatting or the source would be refused.
//
// Entities Telegram detects on its own are no markup. Their text is written
// like any other, and Telegram finds them again when it is sent.
func RenderMarkdown(text string, entities []Entity) (string, bool) {
	formatting := formattingOf(entities)
	if len(formatting) > maxRenderedEntities {
		return "", false
	}

	source, ok := renderMarkdown(text, formatting)
	if !ok || !parsesBackTo(source, text, formatting) {
		return "", false
	}

	return source, true
}

// These bound the time one message takes: the parser counts the text up to
// every entity anew, and reads it again on every level of nesting.
const (
	maxRenderedEntities = 200
	maxRenderedDepth    = 10
)

// parsesBackTo reports whether the parser accepts source and reads it as text
// with the given formatting.
func parsesBackTo(source, text string, formatting []Entity) bool {
	if utf8.RuneCountInString(source) > MaxMarkdownSource {
		return false
	}

	plain, parsed := parseMarkdown(source)
	if plain != text {
		return false
	}

	// What ValidateMarkdown refuses is a kind that converts to no entity.
	if slices.ContainsFunc(parsed, func(ent rawEntity) bool { return convertEntity(ent) == nil }) {
		return false
	}

	return slices.Equal(formattingOf(ConvertEntities(toTelegramEntities(parsed))), formatting)
}

// isAutoDetected reports whether Telegram finds the kind on its own, so that
// leaving it out of the source loses nothing. A kind that is neither here nor
// in nestingRank has no source: it must not pass for plain text.
func isAutoDetected(kind string) bool {
	switch kind {
	case EntityTypeURL, EntityTypeMention, EntityTypeHashtag, EntityTypeCashtag,
		EntityTypeBotCommand, EntityTypeEmail, EntityTypePhone:
		return true
	default:
		return false
	}
}

// formattingOf returns the entities that Telegram does not find on its own, in
// the order the renderer opens them: the outer one first.
func formattingOf(entities []Entity) []Entity {
	formatting := make([]Entity, 0, len(entities))

	for _, ent := range entities {
		if !isAutoDetected(ent.Type) {
			formatting = append(formatting, ent)
		}
	}

	slices.SortFunc(formatting, func(left, right Entity) int {
		return cmp.Or(
			cmp.Compare(left.Offset, right.Offset),
			cmp.Compare(right.Length, left.Length),
			cmp.Compare(nestingRank(left.Type), nestingRank(right.Type)),
			strings.Compare(left.URL, right.URL),
			strings.Compare(left.Language, right.Language),
			strings.Compare(left.CustomEmojiID, right.CustomEmojiID),
		)
	})

	return formatting
}

// nestingRank lists the kinds that have syntax and orders entities over the
// same text from the outside in. A link is inside the markers, because in its
// text they have to flank what they format. What holds no markup comes last.
func nestingRank(kind string) int {
	return slices.Index([]string{
		EntityTypeBlockquote, EntityTypeSpoiler, EntityTypeBold, EntityTypeUnderline, EntityTypeStrike,
		EntityTypeItalic, EntityTypeTextURL, EntityTypeCode, EntityTypePre, EntityTypeCustomEmoji,
	}, kind)
}

// pendingItalic stands for an italic marker until chooseItalics picks one of
// the two. No UTF-8 text holds the byte.
const pendingItalic = 0xFF

// openSpan is an entity whose text is being written.
type openSpan struct {
	Entity

	italic int // index in markdownWriter.italics
}

// italicSpan holds the positions of the two markers in the source.
type italicSpan struct {
	open, close int
}

type markdownWriter struct {
	units     []uint16
	quotes    []Entity
	spans     []Entity
	noSpoiler bool

	out       []byte
	open      []openSpan
	italics   []italicSpan
	verbatim  map[int]int // where code and link targets stand in out, start to end
	afterWord bool        // an underline has just closed, and no word may follow it
}

func renderMarkdown(text string, formatting []Entity) (string, bool) {
	writer := markdownWriter{units: utf16.Encode([]rune(text)), verbatim: map[int]int{}}

	if !writer.takeEntities(formatting) {
		return "", false
	}

	writer.startLine(0)

	for pos := 0; pos < len(writer.units); {
		writer.closeSpans(pos)

		next, ok := writer.openSpans(pos)
		if !ok {
			return "", false
		}

		if next == pos {
			next = writer.writeChar(pos)
		}

		pos = next
	}

	writer.closeSpans(len(writer.units))

	// An entity that begins or ends inside a character is still waiting.
	if len(writer.open) > 0 || len(writer.spans) > 0 {
		return "", false
	}

	return string(writer.chooseItalics()), true
}

// takeEntities splits the formatting into quotes, which are prefixes of lines,
// and spans, which have to nest. It reports false for what has no syntax.
func (writer *markdownWriter) takeEntities(formatting []Entity) bool {
	bars := 0

	for _, ent := range formatting {
		if ent.Offset < 0 || ent.Length <= 0 || ent.Offset+ent.Length > len(writer.units) || nestingRank(ent.Type) == -1 {
			return false
		}

		switch ent.Type {
		case EntityTypeBlockquote:
			writer.quotes = append(writer.quotes, ent)

			continue
		case EntityTypeSpoiler:
			bars += 2
		case EntityTypeCode:
			bars += strings.Count(writer.textOf(ent.Offset, ent.Offset+ent.Length), markerSpoiler)
		case EntityTypeTextURL:
			bars += strings.Count(ent.URL, markerSpoiler)
		}

		writer.spans = append(writer.spans, ent)
	}

	writer.noSpoiler = bars < 2

	return true
}

func (writer *markdownWriter) textOf(start, end int) string {
	return string(utf16.Decode(writer.units[start:end]))
}

// quoted reports whether the line that starts at pos belongs to a quote.
func (writer *markdownWriter) quoted(pos int) bool {
	return slices.ContainsFunc(writer.quotes, func(quote Entity) bool {
		return quote.Offset <= pos && pos < quote.Offset+quote.Length
	})
}

// endsQuote reports whether the character at pos is a line break that a quote
// ends with. Behind a backslash the break is part of the quoted line.
func (writer *markdownWriter) endsQuote(pos int) bool {
	return writer.units[pos] == '\n' && slices.ContainsFunc(writer.quotes, func(quote Entity) bool {
		return quote.Offset+quote.Length == pos+1
	})
}

const quotePrefix = "> "

// startLine writes the quote prefix of the line that starts at pos, if any. It
// has to come before the marker of an entity that starts there.
func (writer *markdownWriter) startLine(pos int) {
	if writer.quoted(pos) {
		writer.write(quotePrefix)
	}
}

func (writer *markdownWriter) write(source string) {
	writer.out = append(writer.out, source...)
}

// writeChar writes the character at pos so that the parser takes it for text,
// and returns the position after it.
func (writer *markdownWriter) writeChar(pos int) int {
	char, width := rune(writer.units[pos]), 1
	if utf16.IsSurrogate(char) && pos+1 < len(writer.units) {
		char, width = utf16.DecodeRune(char, rune(writer.units[pos+1])), surrogatePairLen
	}

	if strings.ContainsRune("\\`*_~|[]<", char) || (writer.afterWord && inWord(char)) ||
		writer.opensBlock(pos) || writer.endsQuote(pos) {
		writer.write(`\`)
	}

	writer.afterWord = false
	writer.out = utf8.AppendRune(writer.out, char)

	if char == '\n' {
		writer.startLine(pos + width)
	}

	return pos + width
}

// opensBlock reports whether the character at pos would begin a quote or an
// indented code block.
func (writer *markdownWriter) opensBlock(pos int) bool {
	if (pos > 0 && writer.units[pos-1] != '\n') || writer.quoted(pos) {
		return false
	}

	rest := writer.textOf(pos, min(pos+len(indentedCodePrefix), len(writer.units)))
	if rest != indentedCodePrefix {
		return strings.HasPrefix(rest, ">")
	}

	line := pos - 1
	for line > 0 && writer.units[line-1] != '\n' {
		line--
	}

	return pos == 0 || strings.TrimSpace(writer.textOf(line, pos)) == ""
}

// closeSpans writes the closing markers of the entities that end at pos.
func (writer *markdownWriter) closeSpans(pos int) {
	for len(writer.open) > 0 {
		span := writer.open[len(writer.open)-1]
		if span.Offset+span.Length != pos {
			return
		}

		writer.open = writer.open[:len(writer.open)-1]
		writer.afterWord = span.Type == EntityTypeUnderline

		switch span.Type {
		case EntityTypeItalic:
			writer.italics[span.italic].close = len(writer.out)
			writer.out = append(writer.out, pendingItalic)
		case EntityTypeTextURL:
			// openSpans has checked that the target can be written.
			target, _ := linkTargetSource(span.URL, writer.noSpoiler)
			writer.write("]")
			writer.verbatim[len(writer.out)] = len(writer.out) + len(target)
			writer.write(target)
		default:
			writer.write(spanMarker(span.Type))
		}
	}
}

// openSpans writes the opening markers of the entities that start at pos. One
// that holds no markup is written whole, and the position after it returned.
func (writer *markdownWriter) openSpans(pos int) (int, bool) {
	for len(writer.spans) > 0 && writer.spans[0].Offset == pos {
		ent := writer.spans[0]
		writer.spans = writer.spans[1:]
		end := ent.Offset + ent.Length

		if !writer.nests(&ent) {
			return pos, false
		}

		if holdsNoMarkup(ent.Type) {
			crossed := len(writer.spans) > 0 && writer.spans[0].Offset < end

			return end, !crossed && writer.writeWhole(&ent)
		}

		if !writer.openSpan(&ent) {
			return pos, false
		}
	}

	return pos, true
}

// nests reports whether an entity fits into those that are open.
func (writer *markdownWriter) nests(ent *Entity) bool {
	if len(writer.open) == 0 {
		return true
	}

	outer := writer.open[len(writer.open)-1]

	return len(writer.open) < maxRenderedDepth && ent.Offset+ent.Length <= outer.Offset+outer.Length
}

func holdsNoMarkup(kind string) bool {
	return kind == EntityTypeCode || kind == EntityTypePre || kind == EntityTypeCustomEmoji
}

func (writer *markdownWriter) openSpan(ent *Entity) bool {
	switch ent.Type {
	case EntityTypeItalic:
		writer.italics = append(writer.italics, italicSpan{open: len(writer.out)})
		writer.out = append(writer.out, pendingItalic)
	case EntityTypeTextURL:
		if _, ok := linkTargetSource(ent.URL, writer.noSpoiler); !ok {
			return false
		}

		writer.write("[")
	default:
		writer.write(spanMarker(ent.Type))
	}

	writer.open = append(writer.open, openSpan{Entity: *ent, italic: len(writer.italics) - 1})

	return true
}

// spanMarker returns the marker of a kind that has the same one on both sides.
func spanMarker(kind string) string {
	for _, marker := range getInlineMarkers() {
		if marker.kind == kind {
			return marker.open
		}
	}

	return ""
}

// writeWhole writes an entity whose text holds no markup.
func (writer *markdownWriter) writeWhole(ent *Entity) bool {
	writer.afterWord = false
	text := writer.textOf(ent.Offset, ent.Offset+ent.Length)

	switch ent.Type {
	case EntityTypePre:
		writer.writePre(ent, text)
	case EntityTypeCode:
		source, ok := codeSpanSource(text, writer.noSpoiler)
		if !ok {
			return false
		}

		start := len(writer.out)
		writer.writeCode(source, ent.Offset)
		writer.verbatim[start] = len(writer.out)
	default:
		writer.write(customEmojiOpen)

		for pos := ent.Offset; pos < ent.Offset+ent.Length; {
			pos = writer.writeChar(pos)
		}

		writer.write("](" + customEmojiURLPrefix + ent.CustomEmojiID + ")")
	}

	return true
}

// writeCode writes the source of the code span whose text starts at pos.
func (writer *markdownWriter) writeCode(source string, pos int) {
	for idx, line := range strings.SplitAfter(source, "\n") {
		if idx > 0 {
			pos += slices.Index(writer.units[pos:], '\n') + 1
			writer.startLine(pos)
		}

		writer.write(line)
	}
}

// writePre writes a fenced block.
func (writer *markdownWriter) writePre(ent *Entity, body string) {
	quoted := writer.quoted(ent.Offset)

	// Whitespace or a list marker before the fence is taken for its
	// indentation, unless the first character is escaped.
	line := bytes.LastIndexByte(writer.out, '\n') + 1
	if quoted {
		line += len(quotePrefix)
	}

	if line < len(writer.out) && fenceIndent(string(writer.out[line:])) != "" {
		writer.out = slices.Insert(writer.out, line, '\\')
	}

	fence := writer.fenceFor(ent, body)

	source := fence + ent.Language + "\n" + body + "\n" + fence
	if quoted {
		source = strings.ReplaceAll(source, "\n", "\n"+quotePrefix)
	}

	writer.write(source)
}

// fenceFor returns a fence that the body does not hold, of a character that
// does not touch the same one before or behind the block.
func (writer *markdownWriter) fenceFor(ent *Entity, body string) string {
	fence := fenceBacktick

	codeBehind := len(writer.spans) > 0 && writer.spans[0].Type == EntityTypeCode &&
		writer.spans[0].Offset == ent.Offset+ent.Length
	if codeBehind || bytes.HasSuffix(writer.out, []byte(markerCode)) {
		fence = fenceTilde
	}

	for strings.Contains(body, fence) {
		fence += fence[:1]
	}

	return fence
}

// codeSpanSource writes code between backticks, or reports false when no
// number of them can hold it. Three would be a fence.
func codeSpanSource(code string, noSpoiler bool) (string, bool) {
	const double = markerCode + markerCode

	if !noSpoiler {
		return markerCode + code + markerCode, findClose(code+markerCode, markerCode) == len(code)
	}

	for _, source := range []string{
		markerCode + code + markerCode,
		double + code + double,
		double + " " + code + " " + double,
	} {
		if read, end := codeSpanAt(source, 0); read == code && end == len(source) {
			return source, true
		}
	}

	return "", false
}

// linkTargetSource writes "(url)" so that the parser reads the same URL back
// whatever follows, or reports false when it cannot.
func linkTargetSource(url string, noSpoiler bool) (string, bool) {
	const behind = "x)"

	for _, source := range []string{
		"(" + url + ")",
		"(<" + strings.NewReplacer("<", `\<`, ">", `\>`).Replace(url) + ">)",
		"(" + strings.NewReplacer("(", `\(`, ")", `\)`).Replace(url) + ")",
	} {
		if target, length := linkTarget(source+behind, noSpoiler); target == url && length == len(source) {
			return source, true
		}
	}

	return "", false
}

// chooseItalics replaces the pending italic markers with "*" or "_" and
// returns the source.
func (writer *markdownWriter) chooseItalics() []byte {
	// Positions of the characters that need a backslash.
	var escapes []int

	for _, italic := range writer.italics {
		char := markerItalicAsterisk[0]

		if !writer.italicFits(italic, char) {
			before, _ := utf8.DecodeLastRune(bytes.TrimRight(writer.out[:italic.open], markerItalicUnderline))
			if writer.italicFits(italic, markerItalicUnderline[0]) && !inWord(before) {
				char = markerItalicUnderline[0]

				after, _ := utf8.DecodeRune(writer.out[italic.close+1:])
				if inWord(after) {
					escapes = append(escapes, italic.close+1)
				}
			}
		}

		writer.out[italic.open], writer.out[italic.close] = char, char
	}

	slices.Sort(escapes)

	for _, pos := range slices.Backward(escapes) {
		writer.out = slices.Insert(writer.out, pos, '\\')
	}

	return writer.out
}

// italicFits reports whether char can mark the italic without being taken for
// a part of another marker, inside or beside it, or for a list marker.
func (writer *markdownWriter) italicFits(italic italicSpan, char byte) bool {
	if char == markerItalicAsterisk[0] && (writer.isBullet(italic.open) || writer.isBullet(italic.close)) {
		return false
	}

	for pos := max(0, italic.open-1); pos < min(italic.close+2, len(writer.out)); pos++ {
		// Without a spoiler the parser steps over these.
		if end, ok := writer.verbatim[pos]; ok && writer.noSpoiler {
			pos = end - 1

			continue
		}

		if writer.isMarker(pos, char) {
			return false
		}
	}

	return true
}

// isBullet reports whether an asterisk at pos would be a list marker.
func (writer *markdownWriter) isBullet(pos int) bool {
	line := string(writer.out[bytes.LastIndexByte(writer.out[:pos], '\n')+1 : pos])

	// The pattern reads the whole line, so most are ruled out first.
	if strings.Trim(line, " \t>-+*.)0123456789") != "" {
		return false
	}

	behind := string(writer.out[pos+1 : min(pos+2, len(writer.out))])

	return strings.HasPrefix(holdBullets(line + markerItalicAsterisk + behind)[len(line):], string(bulletHolder))
}

// isMarker reports whether the byte at pos is char and not escaped.
func (writer *markdownWriter) isMarker(pos int, char byte) bool {
	if writer.out[pos] != char {
		return false
	}

	start := pos
	for start > 0 && writer.out[start-1] == '\\' {
		start--
	}

	return (pos-start)%2 == 0
}
