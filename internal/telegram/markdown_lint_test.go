package telegram

import (
	"strings"
	"testing"
)

func TestLooksLikeMarkdown_Positives(t *testing.T) {
	cases := map[string]string{
		"backtick fence":   "look:\n```go\nfunc main() {}\n```",
		"tilde fence":      "~~~\nraw\n~~~",
		"inline code":      "run `go build` first",
		"bold":             "this is **important** stuff",
		"underline":        "dunder __init__ method",
		"triple underline": "see ___both___ now",
		"uneven underline": "__a___",
		"dunder in parens": "call (or __init__).",
		"dunder with bars": "a || b || c and __a__b",
		"bold italic":      "***both***",
		"bold lead-ins":    "* **Speed**: fast\n* **Size**: small",
		"strike":           "that idea is ~~dead~~ alive",
		"spoiler":          "the killer is ||the butler||",
		"link":             "see [the docs](https://example.com/page)",
		"fence mid-line":   "inline ```code``` fence",
		"bold single rune": "a **b** c",
		"autolink":         "visit <https://example.com/page> now",
		"bold at start":    "**bold** opens the line",
		"link after space": "read [the docs](https://example.com) now",

		"autolink behind an escaped backslash":    `\\<https://x_y>`,
		"autolink behind another escape":          `\*<https://x_y>`,
		"inline code behind an escaped backslash": "\\\\`a`",
		"escaped backtick inside inline code":     "`a\\`b`",
		"link with a title":                       `see [a](https://example.com "b c")`,
		"link with a title in single quotes":      "see [a](https://example.com 'b c')",
		"link in angle brackets":                  "see [a](<b c>)",
		"escaped bracket in angle brackets":       `see [a](<b \> c>)`,
		"custom emoji in angle brackets":          "![🙂](<tg://emoji?id=5>)",
		"emoji link with an open bracket":         "![🙂](<tg://emoji?id=5)",
		"emoji link, open bracket and title":      `![🙂](<tg://emoji?id=5 "t")`,
		"parenthesis in angle brackets":           "![🙂](<tg://emoji?id=5)>)",
		"parentheses in angle brackets":           "![🙂](<tg://emoji?id=5(1)>)",
		"space before the closing angle bracket":  "![🙂](<tg://emoji?id=5 >)",
		"custom emoji with a title":               `![🙂](tg://emoji?id=5 "a")`,
		"escaped quote in a link title":           `see [a](https://example.com "b \" c")`,
		"space before the angle brackets":         "see [a]( <b>)",
		"two backticks inside one":                "`a `` b`",
		"one backtick against two, with bars":     "`a`` ||x ||",
		"one backtick behind two and an escape":   "``\\\\`a`",
		"two backticks behind an escaped one":     "\\```a`` b",
		"two backticks":                           "``a ` b``",
		"two backticks over a line break":         "``a\nb``",
		"brackets, then a remark":                 `see [a](b "c" d)`,
		"link with brackets in its text":          "see [a [1]](https://example.com)",
		"link in italics":                         "*[a](https://example.com)*",
		"custom emoji and a space behind the id":  "![🙂](tg://emoji?id=5 x)",
		"space before the custom emoji target":    "![a]( tg://emoji?id=5 x)",
		"link commonmark refuses":                 "see [a](a@example.com)",
		"custom emoji for a letter":               "![x](tg://emoji?id=5)",
		"custom emoji without the mark":           "a[🙂](tg://emoji?id=5)",
		"custom emoji in a link":                  "a[![🙂](tg://emoji?id=5)](https://example.com)",
		"custom emoji in a link beside a spoiler": "|| x || _[![🙂](tg://emoji?id=5)_](https://example.com)",
		"autolink with another scheme":            "<ftp://example.com>",
		"lambda in C++":                           "auto f = [&](int a) {};",
		"indented log without a blank line":       "log:\n    **a**",
		"italic in bold":                          "**a *b* c**",
		"bold over a line break":                  "**a\nb**",
		"behind the source limit of commonmark":   "**a** " + strings.Repeat("a", MaxMarkdownSource),
	}

	for name, text := range cases {
		if !LooksLikeMarkdown(text) {
			t.Errorf("%s: LooksLikeMarkdown(%q) = false, want true", name, text)
		}
	}
}

func TestLooksLikeMarkdown_Negatives(t *testing.T) {
	cases := map[string]string{
		"plain text":         "just a regular sentence",
		"empty":              "",
		"shell or":           "a || b || c",
		"spaced asterisks":   "x ** y ** z",
		"multiplication":     "5 * 3 * 2 = 30",
		"comparison":         "1 > 2 is false",
		"snake case":         "variable snake_case here",
		"arrow":              "then -> do this",
		"single italic star": "an *emphasis* attempt",
		"single underscore":  "an _emphasis_ attempt",
		"quote line":         "> quoted reply text",
		"bare brackets":      "see [1] and [2] for references",
		"bare url":           "https://example.com/page",
		"lone backtick":      "the ` character",
		"double tilde gap":   "waves ~~ everywhere ~~ here",
		"html-ish tag":       "the <b>tag</b> stays",
		"comparison angle":   "if x < y then y > x",
		"indented log":       "stack:\n    at main.go:10\n    at run.go:5",
		"c boolean or":       "if (a||b) && (c||d) return",
		"python power":       "python: 2**3**2 is 512",
		"go generic call":    "call Foo[T](x) with the type param",
		"index then call":    "see arr[0](fn) there",
		"dunder mid-word":    "the a__b__c identifier",
		"dunder then word":   "the __a__b identifier",
		"dunder with one or": "a || b and __a__b",
		"bullets with bars":  "* a || b\n* c || d",
		"dunder then script": "имя __a__я тут",
		"dunder then accent": "the __a__\u0306 identifier",
		"dunder then vowel":  "the __क__\u093e identifier",
		"dunder then run":    "the __a___b identifier",
		"cyrillic snake":     "имя_поля_тут",
		"blank to fill in":   "* name: _____\n* date: _____",
		"rule of asterisks":  "a\n******\n* b",
		"asterisk bullets":   "* one\n* two",
		"nested bullets":     "- one\n  * two\n  * three",
		"quoted bullets":     "> * one\n> * two",

		"escaped autolink":                       `\<https://x_y>`,
		"autolink behind three backslashes":      `\\\<https://x_y>`,
		"escaped backticks":                      "\\`a\\`",
		"opening backtick escaped":               "\\`a`",
		"emoji target with an open bracket":      "![](<tg://emoji?id=5)",
		"brackets, then a line break":            "see [a](\nb)",
		"one backtick against two":               "use `a`` here",
		"two backticks against one":              "use ``a` here",
		"closing backtick escaped":               "`a\\`",
		"two backticks, line break and spoiler":  "``a\nb`` ||x ||",
		"escaped backticks behind a line break":  "a\n\\`b\\`",
		"emoji target in a link without text":    "[](![](<tg://emoji?id=5 >)",
		"emoji link in a link without text":      "[](x ![a](<tg://emoji?id=5 >)",
		"autolink that holds an angle bracket":   "<https://example.com/<b>",
		"markers in an indented log":             "log:\n\n    **a** and `b`",
		"linked image":                           "[![a](https://example.com/a.png)](https://example.com)",
		"image with an emoji address in a query": "![a](https://example.com/?u=tg://emoji?id=5)",
		"link mid-word with one in a query":      "x[a](https://example.com/?u=tg://emoji?id=5)",
		"link commonmark refuses, mid-word":      "Foo[T](a@example.com)",
		"code in a link text mid-word":           "([`a`](https://example.com))",
		"autolink in a link text mid-word":       "x[<https://example.com>](https://example.org)",
		"escapes alone":                          `C:\*.go and \\host`,
		"target over a line break":               "see [a](b\nc)",
		"custom emoji in a target mid-word":      "x[a](https://example.com/![🙂](tg://emoji?id=5))",
		"bold behind the source limit":           strings.Repeat("a", MaxMarkdownSource) + " **a**",
		"bold around a quote sign alone":         ">** **",
		"bold that begins with a space":          "** a**",
	}

	for name, text := range cases {
		if LooksLikeMarkdown(text) {
			t.Errorf("%s: LooksLikeMarkdown(%q) = true, want false", name, text)
		}
	}
}
