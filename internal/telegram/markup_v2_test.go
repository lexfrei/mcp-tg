package telegram

import (
	"strings"
	"testing"
)

func TestParseMarkdownV2(t *testing.T) {
	checkMarkup(t, ParseModeMarkdownV2, map[string]markupCase{
		"empty":            {"", "", nil},
		"plain text":       {`a & <b , "c" /`, `a & <b , "c" /`, nil},
		"bold":             {"*a*", "a", []string{"bold[a]"}},
		"italic":           {"_a_", "a", []string{"italic[a]"}},
		"underline":        {"__a__", "a", []string{"underline[a]"}},
		"strike":           {"~a~", "a", []string{"strike[a]"}},
		"spoiler":          {"||a||", "a", []string{"spoiler[a]"}},
		"code":             {"`a *b* .!`", "a *b* .!", []string{"code[a *b* .!]"}},
		"code with ticks":  {"`a\\`\\\\`", "a`\\", []string{"code[a`\\]"}},
		"pre":              {"```\na\n```b", "a\nb", []string{"pre[a\n]"}},
		"pre, second line": {"```\n\na```", "\na", []string{"pre[\na]"}},
		"language":         {"```go\na.b()\n```c", "a.b()\nc", []string{"pre[a.b()\n]go"}},
		"pre on one line":  {"```a```", "a", []string{"pre[a]"}},
		"word, then code":  {"```a b```", " b", []string{"pre[ b]a"}},
		"link":             {`[a\.b](https://example.com/x_(y\)\\z)`, "a.b", []string{`text_url[a.b]https://example.com/x_(y)\z`}},
		"link by its text": {`[example\.com] x`, "example.com x", []string{"text_url[example.com]http://example.com/"}},
		"mention":          {"[x](tg://user?id=123)", "x", []string{"mention[x]123"}},
		"mention, short":   {"[x](TG:User/?a=1&id=123#z)", "x", []string{"mention[x]123"}},
		"mention, capital": {"[x](TG://User/?ID=123)", "x", []string{"mention[x]123"}},
		"like a mention":   {"[x](tg://users?id=1)", "x", []string{"text_url[x]tg://users?id=1"}},
		"date named twice": {
			"![x](tg://time?unix=1&format=t&unix=1647531900&format=wdt)", "x",
			[]string{"date[x]1647531900 r=false t=true T=false d=true D=false w=true"},
		},
		"custom emoji": {"![" + robot + "](tg://emoji?id=5)", robot, []string{"custom_emoji[" + robot + "]5"}},
		"date": {
			"![x](tg://time?unix=1647531900&format=wdt)", "x",
			[]string{"date[x]1647531900 r=false t=true T=false d=true D=false w=true"},
		},

		"every reserved character": {
			`\_\*\[\]\(\)\~\` + "`" + `\>\#\+\-\=\|\{\}\.\!\\`, "_*[]()~`>#+-=|{}.!\\", nil,
		},
		"escapes of ordinary ones":   {`\a\1`, "a1", nil},
		"backslash, not an escape":   {`\я \`, `\я \`, nil},
		"offsets in UTF-16":          {robot + "*" + robot + "*", robot + robot, []string{"bold[" + robot + "]"}},
		"nothing inside":             {"a**____~~``b", "ab", nil},
		"underline inside of italic": {"_a __b__ c_", "a b c", []string{"italic[a b c]", "underline[b]"}},
		"three underscores, greedy":  {"__a _b_ __c", "a b c", []string{"underline[a b ]", "italic[b]"}},
		"three underscores, divided": {"___a_**__", "a", []string{"underline[a]", "italic[a]"}},
		"everything nested": {
			"*a _b ~c ||d||~ __e___ f*", "a b c d e f",
			[]string{"bold[a b c d e f]", "italic[b c d e]", "strike[c d]", "spoiler[d]", "underline[e]"},
		},
		"bold in a link":         {"[a *b*](example.com)", "a b", []string{"text_url[a b]http://example.com/", "bold[b]"}},
		"code splits its styles": {"*a `b` c*", "a b c", []string{"bold[a ]", "code[b]", "bold[ c]"}},
		"date splits its styles": {
			"*a![b](tg://time?unix=1)*", "ab",
			[]string{"bold[a]", "date[b]1 r=false t=false T=false d=false D=false w=false"},
		},
		"carriage returns": {
			"\r" + robot + "\r*\r" + robot + "\r\na\r*\r~" + robot + "~\r", robot + robot + "\na" + robot,
			[]string{"bold[" + robot + "\na]", "strike[" + robot + "]"},
		},
		"carriage returns in quotes":        {">a\r\n>b\r\nc", "a\nb\nc", []string{"quote[a\nb\n]"}},
		"carriage return before a quote":    {"\r>a\r\n\r>b", "a\nb", []string{"quote[a\n]", "quote[b]"}},
		"carriage return behind a quote":    {">a\r||\r\nb", "a\nb", []string{"expandable[a\n]"}},
		"marks behind a carriage return":    {">a\n>\r||>\nb", "a\n\nb", []string{"expandable[a\n\n]"}},
		"escaped carriage return":           {">a\\\r\nb\n\\\r>c", "a\nb\nc", []string{"quote[a\n]", "quote[c]"}},
		"carriage returns part underscores": {"_a_\r_b_ _c_\r_d_", "ab cd", []string{"italic[a]", "italic[b]", "italic[c]", "italic[d]"}},
		"carriage return divides three underscores": {
			"___a_\r__", "a", []string{"underline[a]", "italic[a]"},
		},
		"carriage returns in code": {
			robot + "\r`\ra\r`*\r```\ra\rb\r```\rc*", robot + "aabc", []string{"code[a]", "pre[ab]", "bold[c]"},
		},
		"nothing but carriage returns in code": {"a`\r`__\r__b", "ab", nil},
		"line ends behind a fence": {
			"```\r\n\na```b```go\r\na```b```\n\ra```b```go\ra```", "\nabababa",
			[]string{"pre[\na]", "pre[a]go", "pre[a]", "pre[a]go"},
		},
		"carriage returns next to an emoji": {
			"\r![\r" + robot + "\r](tg://emoji?id=5)\ra", robot + "a", []string{"custom_emoji[" + robot + "]5"},
		},

		"quote":                     {">a\n>b", "a\nb", []string{"quote[a\nb]"}},
		"quote, then text":          {">a\nb", "a\nb", []string{"quote[a\n]"}},
		"text, then quote":          {"a\n>b", "a\nb", []string{"quote[b]"}},
		"quote after bold marks":    {"**>a", "a", []string{"quote[a]"}},
		"two quotes":                {">a\n**>b", "a\nb", []string{"quote[a\n]", "quote[b]"}},
		"expandable quote":          {">a\n>b||", "a\nb", []string{"expandable[a\nb]"}},
		"expandable, then text":     {">a||\nb", "a\nb", []string{"expandable[a\n]"}},
		"spoiler ends a quote":      {">||a||", "a", []string{"quote[a]", "spoiler[a]"}},
		"spoiler, then expandable":  {">||a||||", "a", []string{"expandable[a]", "spoiler[a]"}},
		"bold over quoted lines":    {">*a\n>b*", "a\nb", []string{"quote[a\nb]", "bold[a\nb]"}},
		"quote inside of bold":      {"*a\n>b\nc*", "a\nb\nc", []string{"bold[a\nb\nc]", "quote[b\n]"}},
		"code over quoted lines":    {">`a\n>b`", "a\n>b", []string{"quote[a\n>b]", "code[a\n>b]"}},
		"quote sign alone":          {">", "", nil},
		"escaped quote sign":        {`\>a`, ">a", nil},
		"quote after escaped break": {"a\\\n>b", "a\nb", []string{"quote[b]"}},
	})
}

func TestParseMarkdownV2_RefusesMalformedMarkup(t *testing.T) {
	cases := map[string]refusal{
		"bold":              {"a\n*b", 2, 1, `"*" is never closed`},
		"line in code":      {"`a\n`>b", 2, 2, "is reserved here"},
		"return at the end": {">a||\r", 1, 3, `"||" is never closed`},
		"spoiler, return":   {"||\r||", 1, 1, "an empty spoiler hides nothing"},
		"quote, return":     {">\r||\r\na", 1, 3, "the quote has no text"},
		"link, return":      {"[\r](a.com)", 1, 1, "has no text"},
		"link text, return": {"[a\\.com\r]", 1, 1, "its host holds a character no host has"},
		"italic":            {robot + "_b", 1, 2, `"_" is never closed`},
		"underline":         {"__b", 1, 1, `"__" is never closed`},
		"strike":            {"~b", 1, 1, `"~" is never closed`},
		"spoiler":           {"||b", 1, 1, `"||" is never closed`},
		"code":              {"`b", 1, 1, "\"`\" is never closed"},
		"pre":               {"```b", 1, 1, "\"```\" is never closed"},
		"link text":         {"[b", 1, 1, `"[" is never closed`},
		"emoji":             {"![b", 1, 1, `"![" is never closed`},
		"link target":       {"[b](example.com", 1, 4, `needs a ")"`},
		"crossed":           {"*a _b* c_", 1, 9, `"_" is never closed`},
		"triple underscore": {"___a___", 1, 7, `"_" is never closed`},
		"bold out of quote": {">*a\nb*", 1, 2, `"*" is never closed`},
		"bold before quote": {"*a\n>b", 1, 1, `"*" is never closed`},
		"empty spoiler":     {"a||||b", 1, 2, "an empty spoiler hides nothing"},
		"only bold in it":   {"||**||", 1, 1, "an empty spoiler hides nothing"},
		"spoiler of blanks": {"|| \u00a0\t\n||", 1, 1, "an empty spoiler hides nothing"},
		"bars alone":        {">||\nb\n>||", 1, 2, "the quote has no text"},
		"bars, the end":     {">\n> ||", 2, 3, "the quote has no text"},
		"code in a spoiler": {"||`a`||", 1, 3, "would not hide it"},
		"nested in a style": {"||*`a`*b||", 1, 4, "would not hide it"},
		"spoiler in a bold": {"*||`a`||*", 1, 4, "would not hide it"},
		"pre in a spoiler":  {"||```\na```||", 1, 3, "would not hide it"},
		"date in a spoiler": {"||![a](tg://time?unix=1)||", 1, 3, "would not hide it"},
		"spoiler and quote": {"||>a||", 1, 1, `"||" is never closed`},
		"bold cut by quote": {">a *b||\nc", 1, 4, `"*" is never closed`},
		"link to nowhere":   {"[x](foo)", 1, 1, "link"},
		"mention, no ID":    {"[x](tg://user)", 1, 1, "mention"},
		"mention, no query": {"[x](tg://user/id=5)", 1, 1, "mention"},
		"mention, not ID":   {"[x](tg://user?\u0130d=5)", 1, 1, "mention"},
		"mention, bad ID":   {"[x](tg://user?id=abc)", 1, 1, "mention"},
		"mention, ID 0":     {"[x](tg://user?id=0)", 1, 1, "mention"},
		"mention, sign":     {"[x](tg://user?id=+5)", 1, 1, "mention"},
		"mention, too big":  {"[x](tg://user?id=1099511627776)", 1, 1, "mention"},
		"link of its text":  {"[x]", 1, 1, "link"},
		"link, no text":     {"[](example.com)", 1, 1, "no text"},
		"emoji, no target":  {"![" + robot + "]", 1, 1, "tg://emoji"},
		"emoji, other URL":  {"![" + robot + "](https://example.com/a.png)", 1, 1, "tg://emoji"},
		"emoji, bad id":     {"![" + robot + "](tg://emoji?id=05)", 1, 1, "custom emoji id"},
		"emoji, no query":   {"![" + robot + "](tg://emoji/id=5)", 1, 1, "custom emoji id"},
		"emoji on a word":   {"![x](tg://emoji?id=5)", 1, 1, "one emoji"},
		"date, bad time":    {"![x](tg://time?unix=0)", 1, 1, "unix"},
		"date, no query":    {"![x](tg://time/unix=5)", 1, 1, "unix"},
		"date, one bad":     {"![x](tg://time?unix=0&unix=5)", 1, 1, "unix"},
		"date, sign":        {"![x](tg://time?unix=+5)", 1, 1, "unix"},
		"date, bad format":  {"![x](tg://time?unix=1&format=tT)", 1, 1, "format"},
		"bold in a date":    {"![*x*](tg://time?unix=1)", 1, 1, "inside a date"},
		"link in a link":    {"[a [b](example.com)](example.com)", 1, 4, "inside a link"},
		"code in a link":    {"[`b`](example.com)", 1, 2, "inside a link"},
		"emoji in a link":   {"[![" + robot + "](tg://emoji?id=5)](example.com)", 1, 2, "inside a link"},
		"quote in a link":   {"[a\n>b\n](example.com)", 2, 1, "inside a link"},
		"quote mid-line":    {"a>b", 1, 2, `">"`},
	}

	for _, char := range strings.Split("]()>#+-=|{}.!", "") {
		cases["bare "+char] = refusal{"a" + char, 1, 2, `"` + char + `" is reserved`}
	}

	checkRefusals(t, ParseModeMarkdownV2, cases)
}
