package telegram

import (
	"errors"
	"fmt"
	"html"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"
)

const kindMalformed = "malformed"

// markupNode is a piece of a random document: a text, or an entity over its
// children. extra is the language, the target or the document id.
type markupNode struct {
	kind, text, extra string
	children          []*markupNode
}

type markupScope struct {
	styles      []string
	link, quote bool
	verbatim    bool // code and dates may stand in a spoiler, which is refused
	depth       int
}

type markupGenerator struct {
	*rand.Rand
}

func pick[T any](rng *rand.Rand, values ...T) T {
	return values[rng.IntN(len(values))]
}

func (g markupGenerator) words() string {
	var text strings.Builder

	for range 1 + g.IntN(6) {
		text.WriteString(pick(g.Rand, "a", "B", "7", " ", "\n", "\\", "_", "*", "[", "]", "(", ")", "~", "`", ">", "#", "+",
			"-", "=", "|", "{", "}", ".", "!", "<", "&", "\"", "'", "/", "&lt;", "</b>", "\u044f", robot, star, "e\u0301", "\u200d",
			"\r", "\r", "\r\n"))
	}

	if withoutReturns(text.String()) == "" {
		text.WriteString("a") // some entities are refused around no text
	}

	return text.String()
}

func (g markupGenerator) nodes(scope markupScope) []*markupNode {
	var nodes []*markupNode

	for range 1 + g.IntN(4) {
		nodes = append(nodes, &markupNode{text: g.words()})

		if scope.depth < 5 && g.IntN(3) > 0 {
			nodes = append(nodes, g.entity(scope)...)
		}
	}

	return nodes
}

func (g markupGenerator) entity(scope markupScope) []*markupNode {
	scope.depth++

	styles := slices.DeleteFunc(styleKinds(), func(kind string) bool { return slices.Contains(scope.styles, kind) })
	if len(styles) > 0 && (scope.link || g.IntN(2) == 0) {
		kind := pick(g.Rand, styles...)
		scope.styles = append(slices.Clone(scope.styles), kind)

		children := g.nodes(scope)
		if kind == EntityTypeSpoiler {
			children = append(children, &markupNode{text: "a"}) // one over blanks is refused
		}

		return []*markupNode{{kind: kind, children: children}}
	}

	if scope.link {
		return nil
	}

	word := []*markupNode{{text: g.words()}}
	choice := g.IntN(7)

	if !scope.verbatim && slices.Contains(scope.styles, EntityTypeSpoiler) {
		choice = pick(g.Rand, 2, 4, 6)
	}

	switch choice {
	case 0:
		return []*markupNode{{kind: EntityTypeCode, children: word}}
	case 1:
		return []*markupNode{{kind: EntityTypePre, extra: pick(g.Rand, "", "go", "c++"), children: word}}
	case 2:
		emoji := []*markupNode{{text: pick(g.Rand, robot, "\r"+robot, robot+"\r")}}

		return []*markupNode{{kind: EntityTypeCustomEmoji, extra: mascot, children: emoji}}
	case 3:
		return []*markupNode{{kind: kindDate, extra: "1647531900 " + pick(g.Rand, "", "r", "wDT", "dt"), children: word}}
	case 4, 5:
		scope.link = true
		target := pick(g.Rand, `https://example.com/x_(y)\z?a=1&b="2"`, "tg://user?id=123")

		return []*markupNode{{kind: EntityTypeTextURL, extra: target, children: g.nodes(scope)}}
	default:
		return g.quote(scope)
	}
}

// quote spells the quote as MarkdownV2 has it: from the start of a line to the
// end of one, the line break included.
func (g markupGenerator) quote(scope markupScope) []*markupNode {
	if scope.quote {
		return nil
	}

	scope.quote = true
	quote := &markupNode{
		kind: EntityTypeBlockquote, extra: pick(g.Rand, "", expandableQuote),
		children: append(g.nodes(scope), &markupNode{text: "a\n"}),
	}

	return []*markupNode{{text: pick(g.Rand, "\n", "\r\n", "\n\r")}, quote}
}

// document returns a tree whose last quote may end with the text instead of
// with a line break.
func (g markupGenerator) document() []*markupNode {
	nodes := g.nodes(markupScope{})

	if last := nodes[len(nodes)-1]; last.kind == EntityTypeBlockquote && g.IntN(2) == 0 {
		last.children[len(last.children)-1].text = "a"
	}

	return nodes
}

// expected collects the text and the entities the nodes stand for.
type expected struct {
	plain    string
	entities []rawEntity
}

// read returns the ranges of the verbatim entities in the nodes, which no
// style covers.
func (e *expected) read(nodes []*markupNode, styles []string) []stripRange {
	var verbatim []stripRange

	for _, node := range nodes {
		start := utf16Len(e.plain)

		if node.kind == "" {
			e.plain += withoutReturns(node.text)

			continue
		}

		inner := e.read(node.children, append(slices.Clone(styles), node.kind))
		length := utf16Len(e.plain) - start

		if !isStyle(node.kind) {
			e.entities = append(e.entities, rawEntity{start: start, length: length, kind: node.kind, extra: node.extra})
		}

		if isVerbatim(node.kind) {
			inner = []stripRange{{start: start, length: length}}
		}

		if isStyle(node.kind) {
			for _, gap := range append(slices.Clone(inner), stripRange{start: start + length}) {
				if gap.start > start {
					e.entities = append(e.entities, rawEntity{start: start, length: gap.start - start, kind: node.kind})
				}

				start = gap.start + gap.length
			}
		}

		verbatim = append(verbatim, inner...)
	}

	return verbatim
}

func spellRaw(entities []rawEntity) []string {
	spelled := make([]string, 0, len(entities))

	for _, ent := range entities {
		if ent.kind == EntityTypeTextURL {
			if userID, ok := mentionedUser(ent.extra); ok {
				ent.kind, ent.extra = kindMentionName, userID
			}
		}

		spelled = append(spelled, fmt.Sprint(ent.start, " ", ent.length, " ", ent.kind, " ", ent.extra))
	}

	slices.Sort(spelled)

	return spelled
}

func (g markupGenerator) htmlText(text string) string {
	var source strings.Builder

	for _, char := range text {
		switch {
		case char != '<' && char != '&' && g.IntN(20) > 0:
			source.WriteRune(char)
		case g.IntN(3) == 0:
			fmt.Fprintf(&source, "&#%d;", char)
		case g.IntN(2) == 0:
			fmt.Fprintf(&source, "&#x%x;", char)
		default:
			source.WriteString(html.EscapeString(string(char)))
		}
	}

	return source.String()
}

func (g markupGenerator) html(nodes []*markupNode) string {
	var source strings.Builder

	for _, node := range nodes {
		switch node.kind {
		case "":
			source.WriteString(g.htmlText(node.text))
		case kindMalformed:
			source.WriteString(node.text)
		default:
			start, end := g.htmlTags(node)
			source.WriteString(start + g.html(node.children) + end)
		}
	}

	return source.String()
}

func (g markupGenerator) htmlTags(node *markupNode) (string, string) {
	wrap := func(names ...string) (string, string) {
		name := pick(g.Rand, names...)

		return "<" + name + ">", "</" + name + ">"
	}

	switch node.kind {
	case EntityTypeBold:
		return wrap("b", "strong")
	case EntityTypeItalic:
		return wrap("i", "em")
	case EntityTypeUnderline:
		return wrap("u", "ins")
	case EntityTypeStrike:
		return wrap("s", "strike", "del")
	case EntityTypeSpoiler:
		return pick(g.Rand, `<span class="tg-spoiler">`, `<span class='tg-spoiler' >`), "</span>"
	case EntityTypeCode:
		return wrap("code")
	case EntityTypePre:
		if node.extra != "" {
			return `<pre><code class="language-` + node.extra + `">`, "</code></pre>"
		}

		return wrap("pre")
	case EntityTypeCustomEmoji:
		return `<tg-emoji emoji-id="` + node.extra + `">`, "</tg-emoji>"
	case kindDate:
		unix, format, _ := strings.Cut(node.extra, " ")

		return `<tg-time unix="` + unix + `" format="` + format + `">`, "</tg-time>"
	case EntityTypeTextURL:
		return `<a href="` + html.EscapeString(node.extra) + `">`, "</a>"
	default:
		return "<blockquote " + node.extra + ">", "</blockquote>"
	}
}

// v2Writer spells nodes in MarkdownV2.
type v2Writer struct {
	markupGenerator

	source     strings.Builder
	open       []string
	underscore bool // the source ends with a marker of underscores
	quoteEnd   bool // the source ends with a quote
	stuck      bool // there is no way to write the nodes
}

func (w *v2Writer) put(text string) {
	w.source.WriteString(text)
	w.underscore, w.quoteEnd = false, false
}

// marker keeps the underscores of two markers apart with an empty entity, as
// the Bot API's documentation says to, or with a carriage return, which TDLib
// removes later, and two quotes likewise.
func (w *v2Writer) marker(token string) {
	if (w.underscore && token[0] == '_') || (w.quoteEnd && token == ">") {
		switch {
		case w.IntN(4) == 0:
			w.put("\r")
		case !slices.Contains(w.open, EntityTypeBold):
			w.put("**")
		case !slices.Contains(w.open, EntityTypeStrike):
			w.put("~~")
		default:
			w.stuck = true
		}
	}

	w.put(token)
	w.underscore = token[0] == '_'
}

func (w *v2Writer) text(text, special string) {
	inQuote := slices.Contains(w.open, EntityTypeBlockquote) && special != "`\\"

	for _, char := range text {
		switch {
		case char == '\n' && inQuote:
			w.put("\n>")
		case strings.ContainsRune(special, char) || (char < 127 && char != '\n' && w.IntN(20) == 0):
			w.put(`\` + string(char))
		default:
			w.put(string(char))
		}
	}
}

func (w *v2Writer) nodes(nodes []*markupNode) {
	for _, node := range nodes {
		switch node.kind {
		case "":
			w.text(node.text, "\\_*[]()~`>#+-=|{}.!")
		case kindMalformed:
			w.put(node.text)
		case EntityTypeBlockquote:
			w.quote(node)
		case EntityTypeCode:
			w.marker("`")
			w.text(node.children[0].text, "`\\")
			w.marker("`")
		case EntityTypePre:
			w.marker(fenceBacktick + node.extra + pick(w.Rand, "\n", "\r\n"))
			w.text(node.children[0].text, "`\\")
			w.marker(fenceBacktick)
		default:
			w.inline(node)
		}
	}
}

func (w *v2Writer) quote(node *markupNode) {
	w.marker(">")
	w.open = append(w.open, node.kind)

	last := len(node.children) - 1
	w.nodes(node.children[:last])
	w.text(strings.TrimSuffix(node.children[last].text, "\n"), "")

	if node.extra != "" {
		w.put("||")
	}

	w.open = w.open[:len(w.open)-1]

	if strings.HasSuffix(node.children[last].text, "\n") {
		w.put(pick(w.Rand, "\n", "\r\n"))
		w.quoteEnd = true
	}
}

func (w *v2Writer) inline(node *markupNode) {
	tokens := map[string][2]string{
		EntityTypeBold: {"*", "*"}, EntityTypeItalic: {"_", "_"}, EntityTypeUnderline: {"__", "__"},
		EntityTypeStrike: {"~", "~"}, EntityTypeSpoiler: {"||", "||"}, EntityTypeTextURL: {"[", "]"},
		EntityTypeCustomEmoji: {"![", "]"}, kindDate: {"![", "]"},
	}[node.kind]

	w.marker(tokens[0])
	w.open = append(w.open, node.kind)
	w.nodes(node.children)
	w.open = w.open[:len(w.open)-1]
	w.marker(tokens[1])

	unix, format, _ := strings.Cut(node.extra, " ")
	target := strings.NewReplacer(")", `\)`, `\`, `\\`)

	switch node.kind {
	case EntityTypeTextURL:
		w.put("(" + target.Replace(node.extra) + ")")
	case EntityTypeCustomEmoji:
		w.put("(tg://emoji?id=" + node.extra + ")")
	case kindDate:
		w.put("(tg://time?unix=" + unix + "&format=" + format + ")")
	}
}

// spell writes the nodes in a mode, or returns nothing when the mode cannot
// write them.
func (g markupGenerator) spell(nodes []*markupNode, mode string) string {
	if mode == ParseModeHTML {
		return g.html(nodes)
	}

	writer := &v2Writer{markupGenerator: g}
	writer.nodes(nodes)

	if writer.stuck {
		return ""
	}

	return writer.source.String()
}

const randomDocuments = 2000

// A random tree of entities over random text, written in the syntax of a mode,
// has to come back with the same text and the same entities.
func TestParseText_RandomDocumentsComeBack(t *testing.T) {
	for _, mode := range []string{ParseModeHTML, ParseModeMarkdownV2} {
		generator := markupGenerator{rand.New(rand.NewPCG(1, 2))}
		parse := map[string]func(string) (string, []rawEntity, error){
			ParseModeHTML: parseHTML, ParseModeMarkdownV2: parseMarkdownV2,
		}[mode]

		found := map[string]int{}

		for range randomDocuments {
			nodes := generator.document()
			source := generator.spell(nodes, mode)
			if source == "" {
				continue
			}

			var want expected

			want.read(nodes, nil)

			plain, entities, err := parse(source)
			if err != nil {
				t.Fatalf("%s: %q is refused: %v", mode, source, err)
			}

			if plain != want.plain {
				t.Fatalf("%s: %q:\n got %q\nwant %q", mode, source, plain, want.plain)
			}

			got, wanted := spellRaw(entities), spellRaw(want.entities)
			if !slices.Equal(got, wanted) {
				t.Fatalf("%s: %q:\n got %q\nwant %q", mode, source, got, wanted)
			}

			for _, ent := range entities {
				found[ent.kind]++
			}
		}

		if len(found) != len(styleKinds())+7 {
			t.Errorf("%s: the documents hold only these entities: %v", mode, found)
		}
	}
}

// inject puts a malformed piece at a random place outside of code.
func (g markupGenerator) inject(nodes []*markupNode, piece string) []*markupNode {
	pos := g.IntN(len(nodes))

	if node := nodes[pos]; g.IntN(3) > 0 &&
		(isStyle(node.kind) || node.kind == EntityTypeBlockquote || node.kind == EntityTypeTextURL) {
		node.children = g.inject(node.children, piece)

		return nodes
	}

	return slices.Insert(nodes, pos, &markupNode{kind: kindMalformed, text: piece})
}

const secret = "SECRET"

// hide puts the secret into every text of the nodes but an emoji.
func (g markupGenerator) hide(nodes []*markupNode) {
	for _, node := range nodes {
		if node.kind == "" {
			node.text = pick(g.Rand, "", "\r") + secret + pick(g.Rand, "", "\r") + node.text
		}

		if node.kind != EntityTypeCustomEmoji {
			g.hide(node.children)
		}
	}
}

func TestParseText_WhatASpoilerHoldsIsHiddenOrRefused(t *testing.T) {
	parse := map[string]func(string) (string, []rawEntity, error){ParseModeHTML: parseHTML, ParseModeMarkdownV2: parseMarkdownV2}

	// Marks that look as if they hid the secret.
	traps := map[string][]string{
		ParseModeHTML: {
			"<tg-spoiler></tg-spoiler>" + secret + "<tg-spoiler></tg-spoiler>",
			"<tg-spoiler> </tg-spoiler>" + secret + "<tg-spoiler>&#160;</tg-spoiler>",
			`<b><span class="tg-spoiler"><i></i></span>` + secret + "</b>",
			"<tg-spoiler>\r</tg-spoiler>" + secret + "<tg-spoiler>&#13;</tg-spoiler>",
		},
		ParseModeMarkdownV2: {
			"|| ||" + secret + "|| ||", "||\u00a0||" + secret + "||\n||", "\n>||\n> ||\n" + secret + "\n>||\n> ||\n",
			"||||" + secret + "||||", "||**||" + secret + "||**||", "*||||" + secret + "||||*", "\n>a ||||" + secret + "||||\n",
			"\n>||\n" + secret + "\n>||\n", "\n>||\n>" + secret + "\n>||\n", "\n> ||\n" + secret + "\n> ||\n", "\n>\n>||\n" + secret + "\n",
			"||\r||" + secret + "||\r||", "\r||||\r" + secret + "\r||||\r", "\n>||\r\n" + secret + "\n>||\r\n",
			"\n>\r||\n" + secret + "\n>\r||\r\n", "\n>||\r\n\r>" + secret + "\r\n>||\n", "\n>a ||||\r" + secret + "||||\r\n",
		},
	}

	for mode, parse := range parse {
		generator := markupGenerator{rand.New(rand.NewPCG(5, 6))}
		refused := 0

		for range randomDocuments {
			hidden := generator.nodes(markupScope{styles: []string{EntityTypeSpoiler}, verbatim: true, depth: 2})
			generator.hide(hidden)

			node := &markupNode{kind: EntityTypeSpoiler, children: hidden}
			if generator.IntN(2) == 0 {
				outer := pick(generator.Rand, EntityTypeBold, EntityTypeItalic, EntityTypeUnderline, EntityTypeStrike)
				node = &markupNode{kind: outer, children: []*markupNode{{text: generator.words()}, node, {text: generator.words()}}}
			}

			if generator.IntN(4) == 0 {
				node = &markupNode{kind: kindMalformed, text: pick(generator.Rand, traps[mode]...)}
			}

			source := generator.spell([]*markupNode{{text: generator.words()}, node, {text: generator.words()}}, mode)

			plain, entities, err := parse(source)
			if err != nil || source == "" {
				refused++

				continue
			}

			units := make([]bool, utf16Len(plain))

			for _, ent := range entities {
				for unit := ent.start; ent.kind == EntityTypeSpoiler && unit < ent.start+ent.length; unit++ {
					units[unit] = true
				}
			}

			for pos, rest := 0, plain; strings.Contains(rest, secret); {
				before, after, _ := strings.Cut(rest, secret)
				start := pos + utf16Len(before)
				pos, rest = start+len(secret), after

				if slices.Contains(units[start:pos], false) {
					t.Fatalf("%s: %q shows a secret: %q, %+v", mode, source, plain, entities)
				}
			}
		}

		if refused == 0 || refused == randomDocuments {
			t.Errorf("%s: %d of %d sources are refused, want some and not all", mode, refused, randomDocuments)
		}
	}
}

// Left out are mistakes that the text behind them can make good, such as "||", "__" and "[a](".
func TestParseText_RandomDocumentsWithOneMistakeAreRefused(t *testing.T) {
	mistakes := map[string][]string{
		ParseModeHTML: {
			"< ", "<1", "<b>", "</i>", "</>", "<br>", "<i/>", "<p>a</p>", `<b x=1"2>`, "<u =x>a</u>", "<b><i>a</b></i>", "&#xD83D;",
			"<span>a</span>", `<a href="foo">a</a>`, `<a href="https://example.com"></a>`, "<tg-emoji>" + robot + "</tg-emoji>",
			`<tg-emoji emoji-id="5">a</tg-emoji>`, `<tg-time unix="x">a</tg-time>`, "<code><b>a</b></code>",
			"<a>a.com\r</a>", "<pre>\r<code>a</code></pre>", "<tg-spoiler>\r</tg-spoiler>", "<\rb>a</b>",
		},
		ParseModeMarkdownV2: {
			"_", "*", "[", "]", "(", ")", "~", "`", "a>", "#", "+", "-", "=", "|", "{", "}", ".", "!",
			"```", "[a](foo)", "[](example.com)", "![a](tg://emoji?id=5)", "![" + robot + "](tg://emoji?id=x)",
			"![" + robot + "]", "![a](tg://time?unix=0)", "![a](tg://time/unix=1)", "![a](https://example.com)", "[a [b](example.com)](example.com)",
			"[a\\.com\r]", "[\r](example.com)", "![a](tg://time?unix=1\r)",
		},
	}

	for mode, pieces := range mistakes {
		generator := markupGenerator{rand.New(rand.NewPCG(3, 4))}

		for range randomDocuments {
			piece := pick(generator.Rand, pieces...)
			source := generator.spell(generator.inject(generator.document(), piece), mode)
			if source == "" {
				continue
			}

			_, _, err := ParseText(source, mode)

			var markup *MarkupError
			if !errors.As(err, &markup) {
				t.Fatalf("%s: with %q put in this is not refused (%v): %q", mode, piece, err, source)
			}
		}
	}
}

// A parser that reads on from the same place more than once is many times over
// the budget on one of these, which is far above what a linear one takes.
func TestParseText_HostileSourcesTakeLinearTime(t *testing.T) {
	const (
		longer = 16
		budget = 5 * time.Second
	)

	sources := map[string][]struct{ start, unit, end string }{
		ParseModeHTML: {
			{"", "<b><i>", ""},
			{"", "<b>a", ""},
			{"<blockquote>", "<b>", ""},
			{"<b><i><u><s><tg-spoiler>", "a<code>b</code>", "</tg-spoiler></s></u></i></b>"},
			{"", "<b>a</b>", ""},
			{strings.Repeat("<tg-spoiler>", 4*MaxMarkdownSource) + strings.Repeat(" ", 4*MaxMarkdownSource) + "a", "</>", ""},
			{"", "<a>a.a</a>", ""},
			{"<a>", "<b>a.a</b>", "</a>"},
			{"", "&", ""},
			{"", "\r", ""},
			{"", "<b>\r</b>", ""},
			{"", "&lt", ""},
			{"", "&amp;", ""},
			{"", "&#x", ""},
			{"&#", "1", ""},
			{"&", "a", ""},
			{"<", "a", ""},
			{"<b ", "a ", ">"},
			{"<b ", "a='&lt;' ", ">"},
			{"<b a='", "&#1", ""},
			{`<a href="example.com/`, " ", `">a</a>`},
			{`<a href="`, ":@", `">a</a>`},
			{"", "</", ""},
			{"", "\n", "<"},
			{`<a href="tg:user?`, "&id", `=1">a</a>`},
			{"", "<pre><code>a</code></pre>", ""},
			{"<b", " ", ""},
			{"<b>a</b", " ", ""},
		},
		ParseModeMarkdownV2: {
			{"", "*_", ""},
			{"", "~_", ""},
			{"", "_", ""},
			{"", "__", ""},
			{"", "|", ""},
			{">", "\r||", "\n"},
			{"", ">a||\r\n\r", ""},
			{"", "`", ""},
			{"", "**", ""},
			{"", `\_`, ""},
			{"", `\\`, ""},
			{"*_~||", "a`b`", "||~_*"},
			{"", "*a*", ""},
			{"", `[a\.a]`, ""},
			{"[", `*a*\.a`, "]"},
			{"[a](", `\)`, ""},
			{"[a](", "(", ")"},
			{"", ">", ""},
			{">", "a\n>", ""},
			{"", ">a\n\n", ""},
			{"", ">a||\n**", ""},
			{"", "```", ""},
			{"```", "a", ""},
			{"```", "\n", "```"},
			{"`", `\`, ""},
			{"", "[a](example.com)", ""},
			{"", "![" + robot + "](tg://emoji?id=5)", ""},
			{"", "\n", "."},
			{"![a](tg://time?", "&unix", "=1)"},
			{"[a](", ":@", ")"},
		},
	}

	parse := map[string]func(string) (string, []rawEntity, error){ParseModeHTML: parseHTML, ParseModeMarkdownV2: parseMarkdownV2}

	for mode, list := range sources {
		for _, source := range list {
			text := source.start + strings.Repeat(source.unit, longer*MaxMarkdownSource/len(source.unit)) + source.end
			started := cpuTime(t)

			_, _, _ = parse[mode](text)

			if elapsed := cpuTime(t) - started; elapsed > budget {
				t.Errorf("%s: %q repeated: %v, budget %v", mode, source.unit, elapsed, budget)
			}
		}
	}
}
