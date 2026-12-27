package telegram

import (
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// htmlMarkup parses the Bot API's HTML. What its documentation leaves open
// follows parse_html of TDLib.
type htmlMarkup struct {
	*markup
}

func parseHTML(source string) (string, []rawEntity, error) {
	parser := &htmlMarkup{markup: newMarkup(source)}

	for pos := 0; pos < len(source); {
		next, err := parser.step(pos)
		if err != nil {
			return "", nil, err
		}

		pos = next
	}

	if top := parser.top(); top != nil {
		return "", nil, parser.fail(top.source, `"<%s>" is never closed`, top.token)
	}

	plain, entities := parser.result()

	return plain, entities, nil
}

func (parser *htmlMarkup) step(pos int) (int, error) {
	switch parser.source[pos] {
	case '&':
		char, next := decodeHTMLEntity(parser.source, pos)
		if next == pos {
			return parser.copyRune(pos), nil
		}

		if utf16.IsSurrogate(char) {
			return pos, parser.fail(pos, "%s is half of a surrogate pair: write the number of the character itself", parser.source[pos:next])
		}

		parser.write(char)

		return next, nil
	case '<':
		if parser.at(pos+1) == '/' {
			return parser.endTag(pos)
		}

		return parser.startTag(pos)
	default:
		return parser.copyRune(pos), nil
	}
}

// maxNumericEntity is the longest numeric entity TDLib decodes, without its
// semicolon.
const maxNumericEntity = 9

// decodeHTMLEntity reads the entity at pos and returns the position after it,
// or pos when there is none the Bot API knows: the "&" is then plain text.
//
//nolint:gocritic // unnamedResult conflicts with nonamedreturns linter.
func decodeHTMLEntity(text string, pos int) (rune, int) {
	end := pos + 1

	var char rune

	if strings.HasPrefix(text[end:], "#") {
		char, end = decodeNumber(text, end+1)
		if char == 0 || char >= utf8.MaxRune || end-pos > maxNumericEntity {
			return 0, pos
		}
	} else {
		for end < len(text) && isASCIILetter(text[end]) {
			end++
		}

		char = namedHTMLEntity(text[pos+1 : end])
		if char == 0 {
			return 0, pos
		}
	}

	if strings.HasPrefix(text[end:], ";") {
		end++
	}

	return char, end
}

func namedHTMLEntity(name string) rune {
	switch name {
	case "lt":
		return '<'
	case "gt":
		return '>'
	case "amp":
		return '&'
	case "quot":
		return '"'
	default:
		return 0
	}
}

func isASCIILetter(char byte) bool {
	return (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z')
}

// decodeNumber reads the digits of a numeric entity. The value of one too long
// for maxNumericEntity means nothing.
//
//nolint:gocritic // unnamedResult conflicts with nonamedreturns linter.
func decodeNumber(text string, pos int) (rune, int) {
	base, digits := rune(10), "0123456789"

	if pos < len(text) && (text[pos] == 'x' || text[pos] == 'X') {
		base, digits = 16, "0123456789abcdef"
		pos++
	}

	var value rune

	for ; pos < len(text); pos++ {
		digit := strings.IndexRune(digits, unicode.ToLower(rune(text[pos])))
		if digit < 0 {
			break
		}

		value = value*base + rune(digit) //nolint:gosec // digit is an index into digits
	}

	return value, pos
}

const (
	htmlSpan      = "span"
	htmlSpoiler   = "tg-spoiler" // a tag, and the class of a span
	languageClass = "language-"
)

func htmlTagKind(name string) string {
	switch name {
	case "b", "strong":
		return EntityTypeBold
	case "i", "em":
		return EntityTypeItalic
	case "u", "ins":
		return EntityTypeUnderline
	case "s", "strike", "del":
		return EntityTypeStrike
	case htmlSpoiler, htmlSpan:
		return EntityTypeSpoiler
	case "code":
		return EntityTypeCode
	default:
		return htmlTagKindWithExtra(name)
	}
}

func htmlTagKindWithExtra(name string) string {
	switch name {
	case "pre":
		return EntityTypePre
	case "blockquote":
		return EntityTypeBlockquote
	case "a":
		return EntityTypeTextURL
	case "tg-emoji":
		return EntityTypeCustomEmoji
	case "tg-time":
		return kindDate
	default:
		return ""
	}
}

func (parser *htmlMarkup) startTag(begin int) (int, error) {
	pos := parser.nameEnd(begin + 1)
	name := lowerASCII(parser.source[begin+1 : pos])

	switch {
	case name == "":
		return pos, parser.fail(begin, `"<" starts a tag: write &lt; to send it`)
	case parser.at(pos) == 0:
		return pos, parser.fail(begin, "the tag never ends: write &lt; to send the character <")
	}

	kind := htmlTagKind(name)
	if kind == "" {
		return pos, parser.fail(begin, "unsupported tag %.100q: write &lt; to send the character <", name)
	}

	attributes, pos, err := parser.attributes(name, begin, pos)
	if err != nil {
		return pos, err
	}

	if name == htmlSpan && attributes["class"] != htmlSpoiler {
		return pos, parser.fail(begin, `the only span is <span class="tg-spoiler">`)
	}

	return pos, parser.push(kind, tagExtra(kind, attributes), name, begin)
}

// nameEnd returns the end of the tag name at pos.
func (parser *htmlMarkup) nameEnd(pos int) int {
	for !isMarkupBlank(parser.at(pos)) && parser.source[pos] != '>' {
		pos++
	}

	return pos
}

// tagExtra returns what the end of the tag needs to know of its attributes.
func tagExtra(kind string, attributes map[string]string) string {
	switch kind {
	case EntityTypeTextURL:
		return attributes["href"]
	case EntityTypeCustomEmoji:
		return attributes["emoji-id"]
	case kindDate:
		return attributes["unix"] + " " + attributes["format"]
	case EntityTypeCode:
		if language, ok := strings.CutPrefix(attributes["class"], languageClass); ok {
			return language
		}
	case EntityTypeBlockquote:
		if _, ok := attributes[expandableQuote]; ok {
			return expandableQuote
		}
	}

	return ""
}

// attributes reads the attributes behind a tag name and returns the position
// after the tag. As in TDLib, unknown ones are allowed and mean nothing, and of
// one named several times the last with a usable value counts.
//
//nolint:gocritic // unnamedResult conflicts with nonamedreturns linter.
func (parser *htmlMarkup) attributes(tag string, begin, pos int) (map[string]string, int, error) {
	attributes := make(map[string]string)

	for {
		pos = parser.skipBlanks(pos)
		if parser.at(pos) == '>' {
			return attributes, pos + 1, nil
		}

		name, next, err := parser.attributeName(begin, pos)
		if err != nil {
			return nil, pos, err
		}

		pos = next

		if parser.at(pos) != '=' {
			if name == expandableQuote {
				attributes[name] = ""
			}

			continue
		}

		value, next, err := parser.attributeValue(begin, parser.skipBlanks(pos+1))
		if err != nil {
			return nil, pos, err
		}

		pos = next

		if name != "class" || strings.HasPrefix(value, classPrefix(tag)) {
			attributes[name] = value
		}
	}
}

// attributeName returns the name at pos and the position of what follows it and
// the blanks behind it.
//
//nolint:gocritic // unnamedResult conflicts with nonamedreturns linter.
func (parser *htmlMarkup) attributeName(begin, pos int) (string, int, error) {
	start := pos
	for !isMarkupBlank(parser.at(pos)) && strings.IndexByte(`=>/"'`, parser.source[pos]) < 0 {
		pos++
	}

	name := parser.source[start:pos]
	pos = parser.skipBlanks(pos)

	switch {
	case parser.at(pos) == 0:
		return "", pos, parser.fail(begin, "the tag never ends")
	case name == "":
		return "", pos, parser.fail(begin, "the tag has an attribute without a name")
	default:
		return name, pos, nil
	}
}

// classPrefix returns what a class of the tag has to start with to count.
func classPrefix(tag string) string {
	if tag == htmlSpan {
		return "tg-"
	}

	return languageClass
}

func (parser *htmlMarkup) skipBlanks(pos int) int {
	for parser.at(pos) != 0 && isMarkupBlank(parser.source[pos]) {
		pos++
	}

	return pos
}

//nolint:gocritic // unnamedResult conflicts with nonamedreturns linter.
func (parser *htmlMarkup) attributeValue(begin, pos int) (string, int, error) {
	quote := parser.at(pos)
	if quote == '"' || quote == '\'' {
		return parser.quotedValue(begin, pos+1, quote)
	}

	start := pos
	for isASCIILetter(parser.at(pos)) || (parser.at(pos) != 0 && strings.IndexByte("0123456789.-", parser.source[pos]) >= 0) {
		pos++
	}

	switch {
	case parser.at(pos) == 0:
		return "", pos, parser.fail(begin, "the tag never ends")
	case !isMarkupBlank(parser.source[pos]) && parser.source[pos] != '>':
		return "", pos, parser.fail(begin, "an attribute value with anything but letters, digits, periods and hyphens must stand in quotes")
	default:
		return lowerASCII(parser.source[start:pos]), pos, nil
	}
}

//nolint:gocritic // unnamedResult conflicts with nonamedreturns linter.
func (parser *htmlMarkup) quotedValue(begin, pos int, quote byte) (string, int, error) {
	var value strings.Builder

	for ; parser.at(pos) != 0; pos++ {
		if parser.source[pos] == quote {
			return value.String(), pos + 1, nil
		}

		if parser.source[pos] == '&' {
			char, next := decodeHTMLEntity(parser.source, pos)
			if utf16.IsSurrogate(char) {
				return "", pos, parser.fail(begin, "an attribute holds half of a surrogate pair")
			}

			if next > pos {
				value.WriteRune(char)

				pos = next - 1

				continue
			}
		}

		value.WriteByte(parser.source[pos])
	}

	return "", pos, parser.fail(begin, "the tag never ends")
}

func (parser *htmlMarkup) endTag(begin int) (int, error) {
	top := parser.top()
	if top == nil {
		return begin, parser.fail(begin, "this end tag closes nothing")
	}

	start := begin + len("</")
	pos := parser.nameEnd(start)
	name := lowerASCII(parser.source[start:pos])

	pos = parser.skipBlanks(pos)
	if parser.at(pos) != '>' {
		return pos, parser.fail(begin, "the end tag never ends")
	}

	if name != "" && name != top.token {
		return pos, parser.fail(begin, `expected "</%s>", found "</%.100s>"`, top.token, name)
	}

	return pos + 1, parser.closeElement(top)
}

func (parser *htmlMarkup) closeElement(top *openMarkup) error {
	switch top.kind {
	case EntityTypeTextURL:
		if top.extra == "" {
			return parser.popLink(parser.innerText())
		}

		return parser.popLink(top.extra)
	case EntityTypeCustomEmoji:
		return parser.popCustomEmoji(top.extra)
	case kindDate:
		unix, format, _ := strings.Cut(top.extra, " ")

		return parser.popDate(unix, format)
	default:
		return parser.pop(top.kind, top.extra)
	}
}
