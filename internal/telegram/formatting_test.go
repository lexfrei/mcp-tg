package telegram

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/tg"
)

func helpText(t *testing.T, mode string) string {
	t.Helper()

	text, err := FormattingHelp(mode)
	if err != nil {
		t.Fatal(err)
	}

	return text
}

// functionStrings returns the string literals of a function in a source file.
func functionStrings(t *testing.T, path, function string) []string {
	t.Helper()

	file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatal(err)
	}

	var found []string

	for _, decl := range file.Decls {
		fun, ok := decl.(*ast.FuncDecl)
		if !ok || fun.Name.Name != function {
			continue
		}

		ast.Inspect(fun, func(node ast.Node) bool {
			if literal, ok := node.(*ast.BasicLit); ok && literal.Kind == token.STRING {
				value, _ := strconv.Unquote(literal.Value)
				found = append(found, value)
			}

			return true
		})
	}

	if len(found) == 0 {
		t.Fatalf("%s has no function %s with strings", path, function)
	}

	return found
}

func TestFormattingHelp_ShowsEveryMark(t *testing.T) {
	shown := func(mode, opening string) bool {
		return slices.ContainsFunc(strings.Split(helpText(t, mode), "\n"), func(line string) bool {
			rest, ok := strings.CutPrefix(line, "  "+opening)

			// An example of "__" is none of "_".
			return ok && !strings.HasPrefix(rest, opening[:1]) && strings.HasSuffix(line, "]") && !strings.HasSuffix(line, "[none]")
		})
	}

	for _, marker := range getInlineMarkers() {
		if !shown(ParseModeCommonMark, marker.open) {
			t.Errorf("commonmark: no example begins with %s", marker.open)
		}
	}

	for _, marker := range functionStrings(t, "markup_v2.go", "openNext") {
		isMessage := strings.ContainsAny(marker, " ")
		if marker != "" && !isMessage && !shown(ParseModeMarkdownV2, marker) {
			t.Errorf("markdownv2: no example begins with %s", marker)
		}
	}

	tags := append(functionStrings(t, "markup_html.go", "htmlTagKind"), functionStrings(t, "markup_html.go", "htmlTagKindWithExtra")...)
	for _, tag := range append(tags, htmlSpan, htmlSpoiler) {
		if tag != "" && !strings.Contains(helpText(t, ParseModeHTML), "<"+tag) {
			t.Errorf("html: no example shows <%s>", tag)
		}
	}
}

func TestFormattingHelp_ChecklistKindsHold(t *testing.T) {
	_, rest, _ := strings.Cut(helpText(t, ""), "a checklist take only ")
	list, _, _ := strings.Cut(rest, ", and refuse the rest")
	stated := strings.Split(strings.ReplaceAll(list, " and ", ", "), ", ")

	for kind, source := range map[string]string{
		EntityTypeBold: "<b>a</b>", EntityTypeItalic: "<i>a</i>", EntityTypeUnderline: "<u>a</u>", EntityTypeStrike: "<s>a</s>",
		EntityTypeSpoiler: "<tg-spoiler>a</tg-spoiler>", EntityTypeCode: "<code>a</code>", EntityTypePre: "<pre>a</pre>",
		EntityTypeBlockquote: "<blockquote>a</blockquote>", EntityTypeTextURL: `<a href="https://example.com">a</a>`,
		EntityTypeMentionName: `<a href="tg://user?id=1">a</a>`, EntityTypeCustomEmoji: `<tg-emoji emoji-id="1">👍</tg-emoji>`,
		EntityTypeDateTime: `<tg-time unix="1">a</tg-time>`,
	} {
		_, err := checklistText(source, ParseModeHTML)
		if err != nil && !errors.Is(err, ErrChecklistFormatting) {
			t.Fatalf("%s: %v", kind, err)
		}

		if slices.Contains(stated, kind) != (err == nil) {
			t.Errorf("the overview says a checklist takes %v, for %s the answer is %v", stated, kind, err)
		}
	}
}

func TestFormattingHelp_EveryKindReachesEveryRequest(t *testing.T) {
	const source = `<b>a</b> <i>a</i> <u>a</u> <s>a</s> <tg-spoiler>a</tg-spoiler> <code>a</code> <pre>a</pre> ` +
		`<a href="https://example.com">a</a> <a href="tg://user?id=5">a</a> <tg-emoji emoji-id="1">👍</tg-emoji> ` +
		`<tg-time unix="1">a</tg-time> <blockquote>a</blockquote>`

	_, want, err := ParseText(source, ParseModeHTML)
	if err != nil {
		t.Fatal(err)
	}

	for name, write := range textWrites(t) {
		inv := &textInvoker{}
		wrap := newTextWrapper(inv)
		wrap.cache.Store(InputPeer{Type: PeerUser, ID: 5, AccessHash: 77})

		err := write(wrap, source, ParseModeHTML)
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}

		if !slices.EqualFunc(inv.entities, want, func(a, b tg.MessageEntityClass) bool { return a.TypeID() == b.TypeID() }) {
			t.Errorf("%s sends %v, want %v", name, inv.entities, want)
		}
	}
}
