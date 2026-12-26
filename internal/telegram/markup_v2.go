package telegram

import "strings"

// markdownV2 parses the Bot API's MarkdownV2. What its documentation leaves
// open follows parse_markdown_v2 of TDLib.
type markdownV2 struct {
	*markup

	lineStart bool // a ">" here starts a quote
}

func parseMarkdownV2(source string) (string, []rawEntity, error) {
	parser := &markdownV2{markup: newMarkup(source), lineStart: true}

	for pos := 0; pos < len(source); {
		next, err := parser.step(pos)
		if err != nil {
			return "", nil, err
		}

		pos = next
	}

	err := parser.finish()
	if err != nil {
		return "", nil, err
	}

	plain, entities := parser.result()

	return plain, entities, nil
}

func (parser *markdownV2) step(pos int) (int, error) {
	char := parser.source[pos]

	if char == '\\' && escapesNext(parser.at(pos+1)) {
		char = parser.source[pos+1]
		parser.write(rune(char))

		parser.passed(char, char == '\n')

		return pos + len(`\`) + 1, nil
	}

	reserved := "_*[]()~`>#+-=|{}.!\n"
	if top := parser.top(); top != nil && isCode(top.kind) {
		reserved = "`"
	}

	switch {
	case strings.IndexByte(reserved, char) < 0:
		parser.passed(char, false)

		return parser.copyRune(pos), nil
	case char == '\n':
		return parser.lineBreak(pos)
	case parser.closesTop(pos):
		return parser.closeTop(pos)
	default:
		return parser.openNext(pos)
	}
}

// passed notes whether a line starts behind char. A carriage return changes
// nothing in that, as in TDLib.
func (parser *markdownV2) passed(char byte, lineStart bool) {
	if char != carriageReturn {
		parser.lineStart = lineStart
	}
}

func escapesNext(char byte) bool {
	return char > 0 && char <= 126
}

// closesTop reports whether the marker at pos ends the innermost construct.
// "__" is always an underline, so a "_" before another one ends no italic.
func (parser *markdownV2) closesTop(pos int) bool {
	top := parser.top()
	if top == nil {
		return false
	}

	switch top.kind {
	case EntityTypeTextURL, EntityTypeCustomEmoji:
		return parser.source[pos] == ']'
	case EntityTypeItalic:
		return parser.source[pos] == '_' && parser.at(pos+1) != '_'
	case EntityTypeBlockquote:
		return false
	default:
		return strings.HasPrefix(parser.source[pos:], top.token)
	}
}

func (parser *markdownV2) closeTop(pos int) (int, error) {
	top := parser.top()
	pos += len(top.token)

	switch top.kind {
	case EntityTypeTextURL:
		return parser.closeLink(pos)
	case EntityTypeCustomEmoji:
		return parser.closeImage(pos - len("!"))
	default:
		return pos, parser.pop(top.kind, top.extra)
	}
}

func (parser *markdownV2) closeLink(pos int) (int, error) {
	if parser.at(pos) != '(' {
		return pos, parser.popLink(parser.innerText())
	}

	target, pos, err := parser.target(pos)
	if err != nil {
		return pos, err
	}

	return pos, parser.popLink(target)
}

func (parser *markdownV2) closeImage(pos int) (int, error) {
	const wanted = "%q needs a tg://emoji?id= or tg://time?unix= target"

	opened := *parser.top()
	if parser.at(pos) != '(' {
		return pos, parser.fail(opened.source, wanted, opened.token)
	}

	target, pos, err := parser.target(pos)
	if err != nil {
		return pos, err
	}

	if query, ok := tgQuery(target, "emoji"); ok {
		return pos, parser.popCustomEmoji(queryValue(query, "id"))
	}

	if query, ok := tgQuery(target, "time"); ok {
		return pos, parser.popDate(dateQuery(query))
	}

	return pos, parser.fail(opened.source, wanted, opened.token)
}

// target reads the "(...)" at pos and returns the position after it.
//
//nolint:gocritic // unnamedResult conflicts with nonamedreturns linter.
func (parser *markdownV2) target(pos int) (string, int, error) {
	var target strings.Builder

	for next := pos + 1; next < len(parser.source); next++ {
		switch {
		case parser.source[next] == ')':
			return target.String(), next + 1, nil
		case parser.source[next] == '\\' && escapesNext(parser.at(next+1)):
			next++
		}

		target.WriteByte(parser.source[next])
	}

	return "", pos, parser.fail(pos, `the target needs a ")" at its end`)
}

func (parser *markdownV2) openNext(pos int) (int, error) {
	rest := parser.source[pos:]

	if strings.HasPrefix(rest, fenceBacktick) {
		return parser.openPre(pos)
	}

	// "__" and "||" come before what is a part of them.
	for _, marker := range []struct{ token, kind string }{
		{"__", EntityTypeUnderline},
		{"_", EntityTypeItalic},
		{"*", EntityTypeBold},
		{"~", EntityTypeStrike},
		{"||", EntityTypeSpoiler},
		{"`", EntityTypeCode},
		{"[", EntityTypeTextURL},
		{customEmojiOpen, EntityTypeCustomEmoji},
	} {
		if strings.HasPrefix(rest, marker.token) {
			return pos + len(marker.token), parser.push(marker.kind, "", marker.token, pos)
		}
	}

	if rest[0] == '>' && parser.lineStart {
		if parser.depth[EntityTypeBlockquote] > 0 {
			return pos + 1, nil
		}

		return pos + 1, parser.push(EntityTypeBlockquote, "", ">", pos)
	}

	return pos, parser.fail(pos, `the character %q is reserved here: write \%[1]s to send it`, rest[:1])
}

func (parser *markdownV2) openPre(pos int) (int, error) {
	end := pos + len(fenceBacktick)
	start := end

	for !isMarkupBlank(parser.at(end)) && parser.source[end] != '`' {
		end++
	}

	language := parser.source[start:end]
	if end == len(parser.source) || parser.source[end] == '`' {
		language, end = "", start
	}

	return parser.lineEnd(end), parser.push(EntityTypePre, language, fenceBacktick, pos)
}

// lineEnd returns the position after the line end at pos, or pos.
func (parser *markdownV2) lineEnd(pos int) int {
	first, second := parser.at(pos), parser.at(pos+1)

	switch {
	case first != '\n' && first != carriageReturn:
		return pos
	case first != second && (second == '\n' || second == carriageReturn):
		return pos + len("\r\n")
	default:
		return pos + 1
	}
}

// lineBreak writes a line break and ends the quote unless the next line goes
// on with it.
func (parser *markdownV2) lineBreak(pos int) (int, error) {
	ends := parser.depth[EntityTypeBlockquote] > 0 && parser.at(pos+1) != '>'

	extra := ""

	if ends {
		var err error

		extra, err = parser.quoteEnd(pos)
		if err != nil {
			return pos, err
		}
	}

	parser.write('\n')
	parser.lineStart = true

	if ends {
		return pos + 1, parser.pop(EntityTypeBlockquote, extra)
	}

	return pos + 1, nil
}

// quoteEnd leaves the quote that ends at pos as the innermost construct and
// tells whether "||" at its very end makes it expandable.
func (parser *markdownV2) quoteEnd(pos int) (string, error) {
	extra := ""

	marks := parser.top().source

	if parser.top().kind == EntityTypeSpoiler && parser.isLineEnd(marks+len(markerSpoiler), pos) {
		extra = expandableQuote

		parser.discard()
	}

	if top := parser.top(); top.kind != EntityTypeBlockquote {
		return "", parser.unclosed(top)
	}

	if extra != "" && parser.isBlank(parser.top().begin) {
		return "", parser.fail(marks, `this "||" only makes the quote expandable, and the quote has no text: `+
			`to hide text, write "||" right before and right after it`)
	}

	return extra, nil
}

// isLineEnd reports whether the line that ends at end holds nothing behind pos.
// TDLib overlooks a carriage return there, though not at the end of the text.
func (parser *markdownV2) isLineEnd(pos, end int) bool {
	return pos == end ||
		(pos == end-1 && end < len(parser.source) && strings.HasSuffix(parser.text.String(), string(carriageReturn)))
}

func (parser *markdownV2) unclosed(opened *openMarkup) error {
	return parser.fail(opened.source, `%q is never closed: put \ before each character of it to send it as text`, opened.token)
}

func (parser *markdownV2) finish() error {
	if parser.depth[EntityTypeBlockquote] > 0 {
		extra, err := parser.quoteEnd(len(parser.source))
		if err != nil {
			return err
		}

		err = parser.pop(EntityTypeBlockquote, extra)
		if err != nil {
			return err
		}
	}

	if top := parser.top(); top != nil {
		return parser.unclosed(top)
	}

	return nil
}
