package tools

import (
	"cmp"
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/tg"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// formattingOutcome writes what a source becomes the way the texts of the
// formatting tool state it.
func formattingOutcome(source, mode string) (string, error) {
	err := validateTextMarkup(mode, false, source)
	if err != nil {
		return "", err
	}

	plain, entities, err := telegram.ParseText(source, mode)
	if err != nil {
		return "", errors.Wrap(err, "accepted by the validation, refused by the parser")
	}

	slices.SortStableFunc(entities, func(a, b tg.MessageEntityClass) int {
		return cmp.Or(cmp.Compare(a.GetOffset(), b.GetOffset()), cmp.Compare(b.GetLength(), a.GetLength()))
	})

	stated := make([]string, 0, len(entities))
	for _, entity := range entities {
		stated = append(stated, statedEntity(plain, entity))
	}

	if len(stated) == 0 {
		stated = []string{"none"}
	}

	return plain + " [" + strings.Join(stated, ", ") + "]", nil
}

func statedEntity(plain string, raw tg.MessageEntityClass) string {
	units := utf16.Encode([]rune(plain))
	covered := string(utf16.Decode(units[raw.GetOffset() : raw.GetOffset()+raw.GetLength()]))

	// A mention to send has its own type, which reads never return.
	if mention, ok := raw.(*tg.InputMessageEntityMentionName); ok {
		user, _ := mention.UserID.(*tg.InputUser)

		return fmt.Sprintf(`%s "%s" %d`, telegram.EntityTypeMentionName, covered, user.UserID)
	}

	entity := telegram.ConvertEntities([]tg.MessageEntityClass{raw})[0]
	values := []string{fmt.Sprintf(`%s "%s"`, entity.Type, covered), entity.Language, entity.URL}

	switch typed := raw.(type) {
	case *tg.MessageEntityCustomEmoji:
		values = append(values, strconv.FormatInt(typed.DocumentID, 10))
	case *tg.MessageEntityFormattedDate:
		values = append(values, strconv.Itoa(typed.Date), entity.DateTimeFormat)
	case *tg.MessageEntityBlockquote:
		if typed.Collapsed {
			values = append(values, "expandable")
		}
	}

	return strings.Join(slices.DeleteFunc(values, func(value string) bool { return value == "" }), " ")
}

func formattingText(t *testing.T, mode string) string {
	t.Helper()

	result, _, err := NewFormattingHelpHandler()(context.Background(), nil, FormattingHelpParams{Mode: mode})
	if err != nil {
		t.Fatalf("mode %q: %v", mode, err)
	}

	text, ok := result.Content[0].(*mcp.TextContent)
	if !ok || len(result.Content) != 1 {
		t.Fatalf("mode %q: content = %+v, want one text", mode, result.Content)
	}

	return text.Text
}

func formattingModes() []string {
	return []string{telegram.ParseModePlain, telegram.ParseModeCommonMark, telegram.ParseModeMarkdownV2, telegram.ParseModeHTML}
}

// formattingExamples returns the examples a text states: what each source
// becomes, in the notation the text explains.
func formattingExamples(t *testing.T, text string) map[string]string {
	t.Helper()

	examples := map[string]string{}

	for line := range strings.Lines(text) {
		if !strings.HasPrefix(line, "  ") {
			continue
		}

		source, outcome, ok := strings.Cut(strings.TrimSuffix(line[2:], "\n"), " => ")
		if !ok {
			t.Errorf("%q is indented and no example", line)
		}

		examples[strings.ReplaceAll(source, "⏎", "\n")] = strings.ReplaceAll(outcome, "⏎", "\n")
	}

	if len(examples) == 0 {
		t.Fatal("the text shows no example")
	}

	return examples
}

func checkFormattingExamples(t *testing.T, mode, text string) {
	t.Helper()

	for source, stated := range formattingExamples(t, text) {
		got, err := formattingOutcome(source, mode)

		refusal, refused := strings.CutPrefix(stated, "refused: ")

		switch {
		case refused != (err != nil):
			t.Errorf("%s: %q is stated as %q, the parser gives %q, %v", mode, source, stated, got, err)
		case refused && (refusal == "" || !strings.Contains(err.Error(), refusal)):
			t.Errorf("%s: %q is refused with %q, the text says %q", mode, source, err, refusal)
		case !refused && got != stated:
			t.Errorf("%s: %q gives %q, the text says %q", mode, source, got, stated)
		}
	}
}

func TestFormattingHelp_ExamplesHold(t *testing.T) {
	for _, mode := range formattingModes() {
		checkFormattingExamples(t, mode, formattingText(t, mode))
	}
}

// formattingClaim is an entry of the rules file: words of one text or more, and
// what backs them.
type formattingClaim struct{ pages, words, backing string }

// formattingClaims reads the rules file. A page is a mode or the overview. The
// lines under its words are one of these:
//
//	source => outcome   the notation of the examples, run through the parser;
//	                    in the mode the text is about, or in the one named in
//	                    front of the source, as "html: source"
//	@ TestName          another test that holds the words
//	? reason            nothing runs them, and why
func formattingClaims(t *testing.T) []formattingClaim {
	t.Helper()

	raw, err := os.ReadFile("testdata/formatting_rules.txt")
	if err != nil {
		t.Fatal(err)
	}

	entry := regexp.MustCompile(`(?m)^((?:\w+, )*\w+): (.+)\n((?:  .+\n)+)`)

	if rest := entry.ReplaceAllString(string(raw), ""); rest != "" {
		t.Fatalf("not words with their backing: %q", rest)
	}

	matches := entry.FindAllStringSubmatch(string(raw), -1)
	claims := make([]formattingClaim, 0, len(matches))

	for _, match := range matches {
		claims = append(claims, formattingClaim{pages: match[1], words: match[2], backing: match[3]})
	}

	return claims
}

func (c formattingClaim) on(page string) bool {
	return slices.Contains(strings.Split(c.pages, ", "), page)
}

func formattingPages(t *testing.T) map[string]string {
	t.Helper()

	pages := map[string]string{"overview": formattingText(t, "")}
	for _, mode := range formattingModes() {
		pages[mode] = formattingText(t, mode)
	}

	return pages
}

// Every word outside the examples, the headings and the table of marks belongs
// to an entry of the rules file, so a new or reworded sentence fails here until
// somebody decides what backs it.
func TestFormattingHelp_AccountsForEverySentence(t *testing.T) {
	claims := formattingClaims(t)
	slices.SortStableFunc(claims, func(a, b formattingClaim) int { return cmp.Compare(len(b.words), len(a.words)) })

	notProse := regexp.MustCompile(`^(  .*|[A-Z |]*|\S*x\S* {2,}.*)$`)

	for page, text := range formattingPages(t) {
		for line := range strings.Lines(text) {
			rest := strings.TrimSuffix(line, "\n")
			if notProse.MatchString(rest) {
				continue
			}

			for _, claim := range claims {
				if claim.on(page) {
					rest = strings.ReplaceAll(rest, claim.words, "")
				}
			}

			if rest = strings.Trim(rest, " .,:;"); rest != "" {
				t.Errorf("%s: testdata/formatting_rules.txt has no entry for %q", page, rest)
			}
		}
	}
}

func TestFormattingHelp_RulesHold(t *testing.T) {
	pages := formattingPages(t)

	for _, claim := range formattingClaims(t) {
		t.Run(claim.pages+": "+claim.words, func(t *testing.T) {
			for page := range strings.SplitSeq(claim.pages, ", ") {
				if !strings.Contains(pages[page], claim.words) {
					t.Errorf("the text of %s no longer says so", page)
				}
			}

			for line := range strings.Lines(claim.backing) {
				checkFormattingBacking(t, claim, line)
			}
		})
	}
}

func checkFormattingBacking(t *testing.T, claim formattingClaim, line string) {
	t.Helper()

	backing := strings.TrimSpace(line)

	if strings.HasPrefix(backing, "? ") {
		return
	}

	if name, ok := strings.CutPrefix(backing, "@ "); ok {
		if !strings.Contains(formattingTestSources(t), "\nfunc "+name+"(t *testing.T) {") {
			t.Errorf("there is no %s", name)
		}

		return
	}

	mode, example, ok := strings.Cut(backing, ": ")
	if !ok || !slices.Contains(formattingModes(), mode) {
		mode, example = claim.pages, line[2:]
	}

	checkFormattingExamples(t, mode, "  "+example)
}

// formattingTestSources returns the tests an entry of the rules file can name.
func formattingTestSources(t *testing.T) string {
	t.Helper()

	var sources strings.Builder

	for _, dir := range []string{".", "../telegram", "../../cmd/mcp-tg"} {
		names, err := filepath.Glob(dir + "/*_test.go")
		if err != nil {
			t.Fatal(err)
		}

		for _, name := range names {
			source, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}

			sources.Write(source)
		}
	}

	return sources.String()
}

// markReading names what a mark around x does, in the words of the table in the
// overview.
func markReading(t *testing.T, source, mode string) string {
	t.Helper()

	outcome, err := formattingOutcome(source, mode)
	if err != nil {
		t.Fatalf("%s: %q: %v", mode, source, err)
	}

	switch outcome {
	case source + " [none]":
		return "as written"
	case "x [none]":
		return "lost"
	default:
		return regexp.MustCompile(`^x \[(\w+) "x"\]$`).FindStringSubmatch(outcome)[1]
	}
}

func TestFormattingHelp_TableOfMarksHolds(t *testing.T) {
	rows := regexp.MustCompile(`(?m)^(\S*x\S*) +(.*)$`).FindAllStringSubmatch(formattingText(t, ""), -1)
	if len(rows) == 0 {
		t.Fatal("the overview has no table of marks")
	}

	for _, row := range rows {
		cells := regexp.MustCompile(` {2,}`).Split(row[2], -1)

		for column, mode := range []string{telegram.ParseModeCommonMark, telegram.ParseModeMarkdownV2} {
			if got := markReading(t, row[1], mode); got != cells[column] {
				t.Errorf("the overview says %s in %s is %q, the parser reads it as %q", row[1], mode, cells[column], got)
			}
		}
	}
}

func TestFormattingHelp_StatesTheSourceCap(t *testing.T) {
	if want := fmt.Sprintf("at most %d characters", telegram.MaxMarkdownSource); !strings.Contains(formattingText(t, ""), want) {
		t.Errorf("the overview does not say %q", want)
	}
}

// The text is read in one call, next to everything else the model holds.
func TestFormattingHelp_StaysShort(t *testing.T) {
	const (
		overviewBudget = 2500
		modeBudget     = 6000
	)

	if size := utf8.RuneCountInString(formattingText(t, "")); size > overviewBudget {
		t.Errorf("the overview has %d characters, at most %d are allowed", size, overviewBudget)
	}

	for _, mode := range formattingModes() {
		if size := utf8.RuneCountInString(formattingText(t, mode)); size > modeBudget {
			t.Errorf("%s has %d characters, at most %d are allowed", mode, size, modeBudget)
		}
	}
}

// The access settings can remove any other tool, and nothing edits the texts.
func TestFormattingHelp_NamesNoTool(t *testing.T) {
	for _, mode := range append(formattingModes(), "") {
		if named := regexp.MustCompile(`tg_[a-z_]+`).FindString(formattingText(t, mode)); named != "" {
			t.Errorf("mode %q names the tool %s", mode, named)
		}
	}
}

func TestFormattingHelp_RefusesAnUnknownMode(t *testing.T) {
	_, _, err := NewFormattingHelpHandler()(context.Background(), nil, FormattingHelpParams{Mode: "overview"})
	if err == nil {
		t.Error("an unknown mode is accepted")
	}
}

// selfExplanatory are refusals the texts leave out, because the error alone says
// what to correct.
func selfExplanatory() []string {
	return []string{
		"the source is too long to parse: split the text into several messages",
		"code nested in %q must be the whole of its text",
		`the target needs a ")" at its end`,
		"%s is half of a surrogate pair: write the number of the character itself",
		"an attribute holds half of a surrogate pair",
		"the tag never ends: write &lt; to send the character <",
		"the tag never ends",
		"the end tag never ends",
		"the tag has an attribute without a name",
		"an attribute value with anything but letters, digits, periods and hyphens must stand in quotes",
		"a %s link cannot hold another scheme",
		"a %s link has only letters, digits, - and _ in its host",
		"the scheme %.100q is not supported",
		"its port number is wrong",
		"its IPv6 address is wrong",
		"it has no host",
		"its host holds a character no host has",
		"the user name before its host holds a character that needs percent-encoding",
	}
}

// A refusal added to a parser has to be shown in a text or listed above.
func TestFormattingHelp_ShowsEveryRefusal(t *testing.T) {
	var shown []string

	for _, mode := range formattingModes() {
		for source := range formattingExamples(t, formattingText(t, mode)) {
			_, err := formattingOutcome(source, mode)
			if err != nil {
				shown = append(shown, err.Error())
			}
		}
	}

	formats := refusalFormats(t)

	for _, listed := range selfExplanatory() {
		if !slices.Contains(formats, listed) {
			t.Errorf("no parser refuses a text with %q", listed)
		}
	}

	for _, format := range formats {
		pattern := regexp.MustCompile(`%(?:\\\[\d+\\\])?(?:\\\.\d+)?[a-z]`).ReplaceAllString(regexp.QuoteMeta(format), "(?s:.*)")
		isShown := slices.ContainsFunc(shown, regexp.MustCompile(pattern).MatchString)

		if listed := slices.Contains(selfExplanatory(), format); isShown == listed {
			t.Errorf("refusal %q: shown by an example: %v, listed as self-explanatory: %v", format, isShown, listed)
		}
	}
}

// refusalFormats returns the messages the parsers refuse a text with.
func refusalFormats(t *testing.T) []string {
	t.Helper()

	var formats []string

	constants := map[string]ast.Expr{}
	files := make([]*ast.File, 0, 5)

	for _, name := range []string{"markup.go", "markup_v2.go", "markup_html.go", "markup_link.go", "markdown.go"} {
		file, err := parser.ParseFile(token.NewFileSet(), "../telegram/"+name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}

		files = append(files, file)

		ast.Inspect(file, func(node ast.Node) bool {
			if spec, ok := node.(*ast.ValueSpec); ok && len(spec.Names) == len(spec.Values) {
				for idx, ident := range spec.Names {
					constants[ident.Name] = spec.Values[idx]
				}
			}

			return true
		})
	}

	for _, file := range files {
		ast.Inspect(file, func(node ast.Node) bool {
			if call, ok := node.(*ast.CallExpr); ok {
				if arg := refusalArgument(call); arg != nil {
					formats = append(formats, stringValue(t, arg, constants))
				}
			}

			return true
		})
	}

	return formats
}

func refusalArgument(call *ast.CallExpr) ast.Expr {
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return nil
	}

	switch selector.Sel.Name {
	case "fail":
		return call.Args[1]
	case "New", "Errorf":
		return call.Args[0]
	default:
		return nil
	}
}

func stringValue(t *testing.T, expr ast.Expr, constants map[string]ast.Expr) string {
	t.Helper()

	switch typed := expr.(type) {
	case *ast.BasicLit:
		value, err := strconv.Unquote(typed.Value)
		if err != nil {
			t.Fatal(err)
		}

		return value
	case *ast.BinaryExpr:
		return stringValue(t, typed.X, constants) + stringValue(t, typed.Y, constants)
	case *ast.Ident:
		if value, ok := constants[typed.Name]; ok {
			return stringValue(t, value, constants)
		}
	}

	t.Fatalf("the message of a refusal is no string this test can read: %#v", expr)

	return ""
}
