package telegram

import "testing"

func TestParseMarkdown_MarkupInsideALinkText(t *testing.T) {
	const (
		target = "](https://example.com)"
		url    = "]https://example.com"
	)

	checkMarkerCases(t, []markerCase{
		{"bold", "[**b**" + target, "b", []string{"bold[b]", "url[b" + url}},
		{"italic", "[*b*" + target, "b", []string{"italic[b]", "url[b" + url}},
		{"italic, underscore", "[_b_" + target, "b", []string{"italic[b]", "url[b" + url}},
		{"underline", "[__b__" + target, "b", []string{"underline[b]", "url[b" + url}},
		{"strikethrough", "[~~b~~" + target, "b", []string{"strike[b]", "url[b" + url}},
		{"spoiler", "[||b||" + target, "b", []string{"spoiler[b]", "url[b" + url}},
		{"part of the text", "x [a **b** c" + target + " d", "x a b c d", []string{"url[a b c" + url, "bold[b]"}},
		{"nested", "[**a _b_**" + target, "a b", []string{"bold[a b]", "url[a b" + url, "italic[b]"}},
		{"spoiler in italic", "[_||b||_" + target, "b", []string{"spoiler[b]", "italic[b]", "url[b" + url}},
		{"over a list item", "[*x\n* a*" + target, "x\n* a", []string{"italic[x\n* a]", "url[x\n* a" + url}},
		{
			"over a list item, beside a spoiler", "||y|| [*x\n* a*" + target, "y x\n* a",
			[]string{"spoiler[y]", "italic[x\n* a]", "url[x\n* a" + url},
		},
		{"bold in italic", "[*a **b***" + target, "a b", []string{"italic[a b]", "url[a b" + url, "bold[b]"}},
		{"several", "[**a** *b*" + target, "a b", []string{"bold[a]", "url[a b" + url, "italic[b]"}},
		{"italic at the end", "[a _b_" + target, "a b", []string{"url[a b" + url, "italic[b]"}},
		{"link in bold", "**x [*b*" + target + "**", "x b", []string{"bold[x b]", "italic[b]", "url[b" + url}},
		{"beside a spoiler", "||x|| [**b**" + target, "x b", []string{"spoiler[x]", "bold[b]", "url[b" + url}},
		{"emoji before", robot + " [**b**" + target, robot + " b", []string{"bold[b]", "url[b" + url}},
		{"italic that ends in an escaped asterisk", `[*a\**` + target, "a*", []string{"italic[a*]", "url[a*" + url}},
		{"italic that ends in an escaped underscore", `[_a\__` + target, "a_", []string{"italic[a_]", "url[a_" + url}},
		{"escaped asterisk before an italic", `[2\**a*b` + target, "2*ab", []string{"url[2*ab" + url, "italic[a]"}},
		{"escaped asterisk before two", `[*a\***` + target, "*a***", []string{"url[*a***" + url}},
		{"escaped underscore before two", `[_a\___` + target, "_a___", []string{"url[_a___" + url}},
		{"escape in the markup", `[**a\*b**` + target, "a*b", []string{"bold[a*b]", "url[a*b" + url}},
		{"quoted", "> [**b**" + target, "b", []string{"bold[b]", "url[b" + url, "quote[b]"}},
	})
}

func TestParseMarkdown_ABackslashInCodeInsideALinkTextIsAnEscape(t *testing.T) {
	checkMarkerCases(t, []markerCase{
		{"code", "[`a\\_b`](https://example.com)", "`a_b`", []string{"url[`a_b`]https://example.com"}},
		{"address", `[<https://e.x/a\_b>](https://example.com)`, "<https://e.x/a_b>", []string{"url[<https://e.x/a_b>]https://example.com"}},
	})
}

func TestParseMarkdown_CharactersThatStayInALinkText(t *testing.T) {
	const (
		target = "](https://example.com)"
		url    = "]https://example.com"
	)

	texts := map[string]string{
		"products":                        "2 * 3 * 4",
		"spaced doubled markers":          "2 ** 3 ** 4",
		"spaced bars":                     "a || b || c",
		"glob":                            "*.go",
		"two globs":                       "*.go, *_test.go",
		"arguments":                       "f(*args, **kwargs)",
		"bold label before a word":        "**Note:**text",
		"bold parentheses after a word":   "v2**(beta)**",
		"negative power":                  "2**-1**x",
		"arguments without spaces":        "f(*args,**kwargs)",
		"three asterisks after a word":    "v2***(beta)***",
		"product between asterisks":       "*2 * 3 = 6*",
		"power of a product":              "2*a**b",
		"product of a power":              "a**b*c",
		"path glob":                       "*/src/**",
		"glob of every directory":         "*/**",
		"glob that ends in one":           "**x/*",
		"footnotes":                       "a*, b*",
		"identifier":                      "my_var_name",
		"identifier with doubled markers": "user__profile__name",
		"blank":                           "____ a ____",
		"unpaired":                        "**a",
		"nothing between":                 "****",
		"address":                         "https://example.com/a_b_c",
		"address in angle brackets":       "<https://example.com/_a_>",
		"code":                            "`a`",
		"code with markup":                "`**a**`",
		"code between two backticks":      "``a ` *b*``",
		"marker that would end in code":   "*a `b*`",
		"bracketed text":                  "[a]",
		"quote sign":                      "> a",
	}

	cases := make([]markerCase, 0, 2*len(texts))
	for name, text := range texts {
		cases = append(cases,
			markerCase{name, "[" + text + target, text, []string{"url[" + text + url}},
			markerCase{name + ", beside a spoiler", "||x|| [" + text + target, "x " + text, []string{"spoiler[x]", "url[" + text + url}},
		)
	}

	checkMarkerCases(t, cases)
}

// Beside a spoiler the brackets of the link are found with inline code ending
// at the next backtick, and its text is then read by the other rule.
func TestParseMarkdown_ALinkTextYieldsNoOtherLink(t *testing.T) {
	checkMarkerCases(t, []markerCase{
		{
			"link behind uneven backticks", "||x|| [a `[*b*](c)`` *d*](https://example.com)", "x a `[b](c)`` d",
			[]string{"spoiler[x]", "url[a `[b](c)`` d]https://example.com", "italic[b]", "italic[d]"},
		},
	})
}

func TestParseMarkdown_AMarkerBeforeAQuoteSignInALinkTextKeepsIt(t *testing.T) {
	checkMarkerCases(t, []markerCase{
		{"first line", "[**> a**](https://example.com)", "> a", []string{"bold[> a]", "url[> a]https://example.com"}},
		{
			"later line", "[x\n**> a**](https://example.com)", "x\n> a",
			[]string{"url[x\n> a]https://example.com", "bold[> a]"},
		},
	})
}

// Stepping over the link instead could pair the marker with one inside a
// spoiler and send the hidden text readable.
func TestParseMarkdown_AMarkerBeforeALinkCanCloseInItsText(t *testing.T) {
	const url = "]https://example.com"

	checkMarkerCases(t, []markerCase{
		{
			"beside a spoiler", "*see [**docs**](https://example.com)* and ||x||",
			"see [docs](https://example.com) and x",
			[]string{"italic[see []", "italic[docs]", "italic[](https://example.com)]", "spoiler[x]"},
		},
		{
			"behind a list marker, beside a spoiler", "* a [*b*](https://example.com)\n* ||x||",
			" a [b](https://example.com)\n x",
			[]string{"italic[ a []", "italic[](https://example.com)\n]", "spoiler[x]"},
		},
		{
			"no markup in the link text", "*see [docs](https://example.com)* and ||x||", "see docs and x",
			[]string{"italic[see docs]", "url[docs" + url, "spoiler[x]"},
		},
		{
			"no spoiler", "*see [**docs**](https://example.com)*", "see docs",
			[]string{"italic[see docs]", "bold[docs]", "url[docs" + url},
		},
	})
}
