package telegram

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/tg"
)

type markupCase struct {
	source, plain string
	entities      []string
}

// markupEntities spells every entity as kind[text it covers]extra.
func markupEntities(t *testing.T, plain string, entities []tg.MessageEntityClass) []string {
	t.Helper()

	units := utf16.Encode([]rune(plain))
	spelled := make([]string, 0, len(entities))

	for _, ent := range entities {
		start, end := ent.GetOffset(), ent.GetOffset()+ent.GetLength()
		if start < 0 || end > len(units) || start >= end {
			t.Fatalf("entity %#v is outside of the %d units of %q", ent, len(units), plain)
		}

		kind, extra := "", ""

		switch typed := ent.(type) {
		case *tg.InputMessageEntityMentionName:
			user, ok := typed.UserID.(*tg.InputUser)
			if !ok {
				t.Fatalf("mention of %#v", typed.UserID)
			}

			kind, extra = "mention", fmt.Sprint(user.UserID)
		case *tg.MessageEntityFormattedDate:
			kind, extra = "date", fmt.Sprintf("%d r=%t t=%t T=%t d=%t D=%t w=%t", typed.Date,
				typed.Relative, typed.ShortTime, typed.LongTime, typed.ShortDate, typed.LongDate, typed.DayOfWeek)
		case *tg.MessageEntityBlockquote:
			kind = "quote"
			if typed.Collapsed {
				kind = "expandable"
			}
		default:
			converted, _ := entityFromTG(ent)
			kind, extra = converted.Type, converted.URL+converted.Language+converted.CustomEmojiID
		}

		spelled = append(spelled, kind+"["+string(utf16.Decode(units[start:end]))+"]"+extra)
	}

	return spelled
}

func checkMarkup(t *testing.T, mode string, cases map[string]markupCase) {
	t.Helper()

	for name, test := range cases {
		plain, entities, err := ParseText(test.source, mode)
		if err != nil {
			t.Errorf("%s: %q is refused: %v", name, test.source, err)

			continue
		}

		if plain != test.plain {
			t.Errorf("%s: %q: text = %q, want %q", name, test.source, plain, test.plain)

			continue
		}

		got := markupEntities(t, plain, entities)
		slices.Sort(got)
		slices.Sort(test.entities)

		if !slices.Equal(got, test.entities) {
			t.Errorf("%s: %q:\n got %q\nwant %q", name, test.source, got, test.entities)
		}
	}
}

type refusal struct {
	source       string
	line, column int
	problem      string
}

func checkRefusals(t *testing.T, mode string, cases map[string]refusal) {
	t.Helper()

	for name, test := range cases {
		_, _, err := ParseText(test.source, mode)

		var markup *MarkupError
		if !errors.As(err, &markup) {
			t.Errorf("%s: %q: error = %v, want a MarkupError", name, test.source, err)

			continue
		}

		if markup.Line != test.line || markup.Column != test.column || !strings.Contains(markup.Problem, test.problem) {
			t.Errorf("%s: %q: %v, want line %d, column %d and %q", name, test.source, err, test.line, test.column, test.problem)
		}
	}
}

func TestParseText_PlainIsLeftAlone(t *testing.T) {
	const source = "<b>a</b> *b* **c** \r\n"

	plain, entities, err := ParseText(source, ParseModePlain)
	if plain != source || entities != nil || err != nil {
		t.Errorf("ParseText = %q, %v, %v, want the text unchanged", plain, entities, err)
	}
}

func TestParseText_CommonMarkReadsLikeParseMarkdown(t *testing.T) {
	const source = "**a** [b](https://example.com) <b>c</b>"

	wantPlain, wantEntities := ParseMarkdown(source)

	plain, entities, err := ParseText(source, ParseModeCommonMark)
	if err != nil || plain != wantPlain || len(entities) != len(wantEntities) {
		t.Errorf("ParseText = %q, %v, %v, want %q, %v", plain, entities, err, wantPlain, wantEntities)
	}
}

func TestParseText_CapsTheSourceLength(t *testing.T) {
	longest := strings.Repeat(robot, MaxMarkdownSource)

	for _, mode := range []string{ParseModeHTML, ParseModeMarkdownV2} {
		_, _, err := ParseText(longest, mode)
		if err != nil {
			t.Errorf("%s: a source of exactly the limit: %v", mode, err)
		}

		_, _, err = ParseText(longest+"a", mode)
		if !errors.Is(err, ErrMarkdownTooLong) {
			t.Errorf("%s: a source one over the limit: %v, want ErrMarkdownTooLong", mode, err)
		}
	}
}

// TDLib knows no mailto: scheme and makes a login of what stands before the "@".
func TestParseText_RefusesALoginWithoutAScheme(t *testing.T) {
	for source, mode := range map[string]string{
		`<a href="mailto:a@example.com">b</a>`: ParseModeHTML,
		"[b](mailto:a@example.com)":            ParseModeMarkdownV2,
	} {
		_, _, err := ParseText(source, mode)
		if err == nil || !strings.Contains(err.Error(), `the website "example.com" with "mailto:a" as a login`) {
			t.Errorf("%s: %s: %v, want an error that names the website and the login", mode, source, err)
		}
	}

	for source, mode := range map[string]string{
		"<a>a@example.com</a>": ParseModeHTML,
		"[a@example\\.com]":    ParseModeMarkdownV2,
	} {
		plain, _, err := ParseText(source, mode)
		if err == nil {
			t.Errorf("%s: %s is sent as %q, want an error", mode, source, plain)
		}
	}
}

// An address no website has opens none, so the error names what is wrong with it.
func TestCheckedLink_NamesALoginOnlyInAWorkingAddress(t *testing.T) {
	for link, want := range map[string]string{
		"a@b://example.com":     "its port number is wrong",
		"a@example.com:0":       "its port number is wrong",
		"mailto:a@":             "it has no host",
		"a@localhost":           "its host has no dot",
		"a@example.com:80/path": `the website "example.com:80" with "a" as a login`,
	} {
		_, err := checkedLink(link)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("checkedLink(%q): %v, want an error with %q", link, err, want)
		}
	}
}

func TestParseText_LinksAreCheckedLikeTheBotAPI(t *testing.T) {
	accepted := map[string]string{
		"example.com":                           "http://example.com/",
		"EXAMPLE.com/Path":                      "http://example.com/Path",
		"HTTPS://example.com?q=a b":             "https://example.com/?q=a%20b",
		"https://user:pw@example.com:8080/#x":   "https://user:pw@example.com:8080/#x",
		"http://example.com:0080":               "http://example.com:80/",
		"http://[2001:db8::1]:80/":              "http://[2001:db8::1]:80/",
		"https://пример.example/\u043f":         "https://пример.example/\u043f",
		"tg://resolve?domain=a":                 "tg://resolve?domain=a",
		"TG:resolve":                            "tg://resolve/",
		"ton://transfer/x":                      "ton://transfer/x",
		"tonsite://example.ton":                 "tonsite://example.ton/",
		"https://example.com/%zz?a=<b>&c=\"d\"": "https://example.com/%zz?a=<b>&c=\"d\"",
		"http://mailto:a@example.com":           "http://mailto:a@example.com/",
		"tonsite://a@example.ton":               "tonsite://a@example.ton/",
		"example.com/@a?b=@c#@d":                "http://example.com/@a?b=@c#@d",
		"https://a%20b.example/":                "https://a%20b.example/",
		"http://\u0130stanbul.example":          "http://\u0130stanbul.example/",
		"http://a\"b@[2001:DB8::1]/":            "http://a\"b@[2001:db8::1]/",
	}

	for link, want := range accepted {
		got, err := checkedLink(link)
		if err != nil || got != want {
			t.Errorf("checkedLink(%q) = %q, %v, want %q", link, got, err, want)
		}
	}

	for _, link := range []string{
		"", "foo", ".", "/path", "https://", "https://localhost", "ftp://example.com", "javascript:alert(1)",
		"http://example.com:0", "http://example.com:70000", "http://exa mple.com",
		"http://[2001:db8::zz]/", "http://a%2.example", "tg://a.b", "tg://https://example.com", "tg://a:80", "tonsite://a",
		"tonsite://http://example.com", "tg://u@a", "http://a\"b.example",
		"mailto:a@example.com?subject=b", "sip:a@example.com", "a@example.com", "@example.com", "a:b@example.com:80/c",
		"http:a@example.com", "a@[2001:db8::1]", "tonsite:a@example.ton",
	} {
		got, err := checkedLink(link)
		if err == nil {
			t.Errorf("checkedLink(%q) = %q, want an error", link, got)
		}
	}
}
