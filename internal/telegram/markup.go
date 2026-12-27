package telegram

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/tg"
)

// MarkupError is returned for an html or markdownv2 text the Bot API would
// refuse, or accept without one of its entities. Line and Column count from 1,
// and Column counts characters.
type MarkupError struct {
	Line, Column int
	Problem      string
}

func (e *MarkupError) Error() string {
	return fmt.Sprintf("line %d, column %d: %s", e.Line, e.Column, e.Problem)
}

// ParseText turns a text written in the given parse mode into the text to send
// and its entities, without the blanks at its end. Only html and markdownv2 can
// fail; the mistakes of a commonmark text are named by ValidateMarkdown. An
// unknown mode is plain, which leaves the text as it is.
//
// A mention by user ID comes out as an InputMessageEntityMentionName without
// an access hash, which the parser cannot know.
func ParseText(text, mode string) (string, []tg.MessageEntityClass, error) {
	parse := parseHTML

	switch {
	case IsCommonMarkParseMode(mode):
		plain, entities := trimEnd(parseMarkdown(text))

		return plain, toTelegramEntities(entities), nil
	case mode == ParseModeMarkdownV2:
		parse = parseMarkdownV2
	case mode != ParseModeHTML:
		return text, nil, nil
	}

	err := checkSourceLength(text)
	if err != nil {
		return "", nil, err
	}

	plain, entities, err := parse(strings.ToValidUTF8(text, string(utf8.RuneError)))
	if err != nil {
		return "", nil, err
	}

	plain, entities = trimEnd(plain, entities)

	return plain, toTelegramEntities(entities), nil
}

// trimEnd takes the blanks off the end of the text and shortens the entities to
// what is left; toTelegramEntities drops the ones left with nothing. Telegram
// trims the end too, and it drops a whole entity that reaches into what it
// trimmed. The start is left alone: the entities there were seen to survive.
func trimEnd(text string, entities []rawEntity) (string, []rawEntity) {
	text = strings.TrimRightFunc(text, isTrimmed)
	end := utf16Len(text)

	for idx := range entities {
		entities[idx].length = min(entities[idx].length, end-entities[idx].start)
	}

	return text, entities
}

// isTrimmed follows TDLib's fix_formatted_text, which removes carriage returns
// and U+2028 to U+202E, turns the control characters below U+0020 into spaces
// except for the line feed, and then trims spaces and line feeds. A no-break
// space stays. TDLib also removes U+030A, U+0333 and U+033F, which are no
// blanks but a part of the letter before them.
func isTrimmed(char rune) bool {
	return char <= ' ' || char >= '\u2028' && char <= '\u202e'
}

const carriageReturn = '\r'

// kindMentionName and kindDate have their value in rawEntity.extra: a user ID,
// and a Unix time followed by a space and a format. expandableQuote is the
// extra of a collapsed quote.
const (
	kindMentionName = EntityTypeMentionName
	kindDate        = EntityTypeDateTime
	expandableQuote = "expandable"
)

// openMarkup is a construct whose end has not been read yet.
type openMarkup struct {
	kind   string
	extra  string
	token  string // how the source spells the opening
	source int    // where the source opens it, in bytes
	start  int    // where its text starts, in UTF-16 code units
	begin  int    // the same in bytes
	inner  string // kind of the last construct opened directly inside
	filled int    // length of the pre or code directly inside, in bytes
}

// markup collects the text and the entities of one source for both parsers.
type markup struct {
	source   string
	text     strings.Builder // with the carriage returns, which TDLib drops after parsing
	units    int             // length of text in UTF-16 code units, without them
	inked    int             // where the last character of text that is not a blank ends, in bytes
	open     []openMarkup
	depth    map[string]int
	segment  map[string]int // where the open entity of a style starts
	entities []rawEntity
}

func newMarkup(source string) *markup {
	return &markup{source: source, depth: make(map[string]int), segment: make(map[string]int)}
}

// at returns the byte of the source at pos, or 0 behind its end.
func (m *markup) at(pos int) byte {
	if pos >= len(m.source) {
		return 0
	}

	return m.source[pos]
}

func (m *markup) fail(pos int, format string, args ...any) error {
	before := m.source[:pos]
	line := strings.LastIndexByte(before, '\n') + 1

	return &MarkupError{
		Line:    1 + strings.Count(before, "\n"),
		Column:  1 + utf8.RuneCountInString(before[line:]),
		Problem: fmt.Sprintf(format, args...),
	}
}

func (m *markup) write(char rune) {
	m.text.WriteRune(char)

	if !unicode.IsSpace(char) {
		m.inked = m.text.Len()
	}

	if char != carriageReturn {
		m.units += utf16.RuneLen(char)
	}
}

// copyRune writes the character of the source at pos and returns the position
// after it.
func (m *markup) copyRune(pos int) int {
	char, size := utf8.DecodeRuneInString(m.source[pos:])
	m.write(char)

	return pos + size
}

// isBlank reports whether the text that starts at begin holds nothing to see.
// Nested constructs ask for the same text again, so it must not be read here.
func (m *markup) isBlank(begin int) bool {
	return m.inked <= begin
}

func styleKinds() []string {
	return []string{EntityTypeBold, EntityTypeItalic, EntityTypeUnderline, EntityTypeStrike, EntityTypeSpoiler}
}

func isStyle(kind string) bool {
	return slices.Contains(styleKinds(), kind)
}

// isVerbatim reports whether an entity holds no other one and no style covers
// it: Telegram's rule for code, and TDLib's for dates.
func isVerbatim(kind string) bool {
	return isCode(kind) || kind == kindDate
}

func isCode(kind string) bool {
	return kind == EntityTypeCode || kind == EntityTypePre
}

// top returns the innermost open construct, or nil.
func (m *markup) top() *openMarkup {
	if len(m.open) == 0 {
		return nil
	}

	return &m.open[len(m.open)-1]
}

// push opens a construct, unless Telegram's nesting rules would cost the
// message its entity. The Bot API drops such an entity and says nothing.
func (m *markup) push(kind, extra, token string, pos int) error {
	outside := m.whyNotInside(kind)
	if outside != "" {
		return m.fail(pos, "%q cannot stand inside %s", token, outside)
	}

	if parent := m.top(); parent != nil {
		parent.inner = kind
	}

	if m.depth[kind] == 0 {
		m.segment[kind] = m.units
	}

	m.depth[kind]++
	m.open = append(m.open, openMarkup{
		kind: kind, extra: extra, token: token, source: pos, start: m.units, begin: m.text.Len(),
	})

	return nil
}

func (m *markup) whyNotInside(kind string) string {
	if parent := m.top(); parent != nil && isCode(parent.kind) {
		if m.pairsWithCode(parent, kind) {
			return ""
		}

		return "inline code or a code block"
	}

	switch {
	case m.depth[kindDate] > 0:
		return "a date"
	case isStyle(kind):
		return ""
	case m.depth[EntityTypeTextURL]+m.depth[EntityTypeCustomEmoji] > 0:
		return "a link or a custom emoji"
	case kind == EntityTypeBlockquote && m.depth[EntityTypeBlockquote] > 0:
		return "a quote"
	default:
		return ""
	}
}

// pairsWithCode reports whether kind makes one block with the parent, as in
// <pre><code>.
func (m *markup) pairsWithCode(parent *openMarkup, kind string) bool {
	return isCode(kind) && kind != parent.kind && parent.inner == "" && parent.begin == m.text.Len() &&
		m.depth[EntityTypeCode]+m.depth[EntityTypePre] == 1
}

// discard forgets the innermost construct and returns it.
func (m *markup) discard() openMarkup {
	last := len(m.open) - 1
	closed := m.open[last]
	m.open = m.open[:last]
	m.depth[closed.kind]--

	return closed
}

// pop closes the innermost construct as an entity of the given kind, which for
// a link or an image is known only now.
func (m *markup) pop(kind, extra string) error {
	closed := m.discard()
	length := m.units - closed.start

	switch {
	case isStyle(kind):
		return m.popStyle(&closed)
	case isCode(kind):
		return m.popCode(&closed)
	case length == 0 && kind != EntityTypeBlockquote:
		return m.fail(closed.source, "%q has no text for its entity", closed.token)
	case kind == kindDate:
		if closed.inner != "" {
			return m.fail(closed.source, "no other markup can stand inside a date")
		}

		err := m.splitStyles(&closed)
		if err != nil {
			return err
		}
	}

	m.add(kind, extra, closed.start)

	return nil
}

func (m *markup) popStyle(closed *openMarkup) error {
	if closed.kind == EntityTypeSpoiler && m.isBlank(closed.begin) {
		return m.fail(closed.source, "an empty spoiler hides nothing: to hide the text next to it, "+
			"put that text inside, with one mark on each side of it")
	}

	if m.depth[closed.kind] == 0 {
		m.add(closed.kind, "", m.segment[closed.kind])
	}

	return nil
}

func (m *markup) popCode(closed *openMarkup) error {
	size := m.text.Len() - closed.begin

	if parent := m.top(); parent != nil && isCode(parent.kind) {
		parent.filled = size
		parent.extra += closed.extra

		return nil
	}

	kind, language := closed.kind, ""

	if closed.inner != "" {
		if closed.filled != size {
			return m.fail(closed.source, "code nested in %q must be the whole of its text", closed.token)
		}

		kind = EntityTypePre
	}

	if kind == EntityTypePre {
		language = closed.extra
	}

	if m.units > closed.start {
		err := m.splitStyles(closed)
		if err != nil {
			return err
		}
	}

	m.add(kind, language, closed.start)

	return nil
}

// spoilerShowsIt says why code, and a date, cannot stand inside a spoiler.
const spoilerShowsIt = "cannot stand inside a spoiler, which would not hide it: write the one without the other"

// splitStyles ends the open styles where the closed construct starts and begins
// them again here, so that they surround it instead of covering it. TDLib does
// that to a spoiler too, which sends what it should hide in the open.
func (m *markup) splitStyles(closed *openMarkup) error {
	if m.depth[EntityTypeSpoiler] > 0 {
		return m.fail(closed.source, "%q "+spoilerShowsIt, closed.token)
	}

	for _, kind := range styleKinds() {
		if m.depth[kind] == 0 {
			continue
		}

		if length := closed.start - m.segment[kind]; length > 0 {
			m.entities = append(m.entities, rawEntity{start: m.segment[kind], length: length, kind: kind})
		}

		m.segment[kind] = m.units
	}

	return nil
}

// add records an entity from start to the end of the text so far.
func (m *markup) add(kind, extra string, start int) {
	if m.units > start {
		m.entities = append(m.entities, rawEntity{start: start, length: m.units - start, kind: kind, extra: extra})
	}
}

// result returns the text and its entities, sorted by start, the longer ones first.
func (m *markup) result() (string, []rawEntity) {
	slices.SortStableFunc(m.entities, func(a, b rawEntity) int {
		return cmp.Or(cmp.Compare(a.start, b.start), cmp.Compare(b.length, a.length))
	})

	return withoutReturns(m.text.String()), m.entities
}

func withoutReturns(text string) string {
	return strings.ReplaceAll(text, string(carriageReturn), "")
}

// innerText returns the text of the innermost open construct so far, with its
// carriage returns: TDLib takes them for a part of an address.
func (m *markup) innerText() string {
	return m.text.String()[m.top().begin:]
}

// popLink closes a link to target.
func (m *markup) popLink(target string) error {
	if userID, ok := mentionedUser(target); ok {
		if !isPositive(userID, maxUserID) {
			return m.fail(m.top().source, "a mention needs tg://user?id= with the ID of a user, not %.100q", target)
		}

		return m.pop(kindMentionName, userID)
	}

	link, err := checkedLink(target)
	if err != nil {
		return m.fail(m.top().source, "the link target %.100q is not usable: %v", target, err)
	}

	return m.pop(EntityTypeTextURL, link)
}

func (m *markup) popCustomEmoji(documentID string) error {
	switch opened := m.top(); {
	case !isCustomEmojiID(documentID) || documentID[0] == '0':
		return m.fail(opened.source, "%.100q is not a custom emoji id: it must be a positive decimal document id", documentID)
	case !isEmoji(withoutReturns(m.innerText())):
		return m.fail(opened.source, "a custom emoji must stand on exactly one emoji: "+
			"Telegram drops it from any other text and sends that text alone")
	default:
		return m.pop(EntityTypeCustomEmoji, documentID)
	}
}

func (m *markup) popDate(unix, format string) error {
	switch opened := m.top(); {
	case !isUnixTime(unix):
		return m.fail(opened.source, "a date needs a positive unix time, not %.100q", unix)
	case !dateFormat.MatchString(format):
		return m.fail(opened.source, "%.100q is not a date format: it is r or, in this order, w, d or D, and t or T", format)
	default:
		return m.pop(kindDate, unix+" "+format)
	}
}

// dateFormat is the expression the Bot API documents.
var dateFormat = regexp.MustCompile(`^(?:r|w?[dD]?[tT]?)$`)

func dateEntity(ent rawEntity) tg.MessageEntityClass {
	unix, format, _ := strings.Cut(ent.extra, " ")

	date, err := strconv.Atoi(unix)
	if err != nil {
		return nil
	}

	return &tg.MessageEntityFormattedDate{
		Offset: ent.start, Length: ent.length, Date: date,
		Relative:  strings.Contains(format, "r"),
		DayOfWeek: strings.Contains(format, "w"),
		ShortDate: strings.Contains(format, "d"),
		LongDate:  strings.Contains(format, "D"),
		ShortTime: strings.Contains(format, "t"),
		LongTime:  strings.Contains(format, "T"),
	}
}

func mentionEntity(ent rawEntity) tg.MessageEntityClass {
	userID, err := strconv.ParseInt(ent.extra, 10, 64)
	if err != nil {
		return nil
	}

	return &tg.InputMessageEntityMentionName{
		Offset: ent.start, Length: ent.length, UserID: &tg.InputUser{UserID: userID},
	}
}

// isMarkupBlank is TDLib's is_space, which takes the end of the text for one.
func isMarkupBlank(char byte) bool {
	return char == 0 || strings.IndexByte(" \t\r\n\v", char) >= 0
}

// checkSourceLength holds a source with markup to MaxMarkdownSource.
func checkSourceLength(text string) error {
	if length := utf8.RuneCountInString(text); length > MaxMarkdownSource {
		return errors.Wrapf(ErrMarkdownTooLong, "%d characters with the markup, at most %d are accepted", length, MaxMarkdownSource)
	}

	return nil
}
