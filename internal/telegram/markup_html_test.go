package telegram

import "testing"

func TestParseHTML(t *testing.T) {
	checkMarkup(t, ParseModeHTML, map[string]markupCase{
		"empty":        {"", "", nil},
		"plain text":   {"a > b, 2*3 _x_", "a > b, 2*3 _x_", nil},
		"bold":         {"<b>a</b> <strong>b</strong>", "a b", []string{"bold[a]", "bold[b]"}},
		"italic":       {"<i>a</i> <em>b</em>", "a b", []string{"italic[a]", "italic[b]"}},
		"underline":    {"<u>a</u> <ins>b</ins>", "a b", []string{"underline[a]", "underline[b]"}},
		"strike":       {"<s>a</s> <strike>b</strike> <del>c</del>", "a b c", []string{"strike[a]", "strike[b]", "strike[c]"}},
		"spoiler":      {`<span class="tg-spoiler">a</span> <tg-spoiler>b</tg-spoiler>`, "a b", []string{"spoiler[a]", "spoiler[b]"}},
		"code":         {"<code>a &lt; b</code>", "a < b", []string{"code[a < b]"}},
		"pre":          {"<pre>a\n  b</pre>", "a\n  b", []string{"pre[a\n  b]"}},
		"pre and code": {"<pre><code>a</code></pre>", "a", []string{"pre[a]"}},
		"language":     {`<pre><code class="language-go">a</code></pre>`, "a", []string{"pre[a]go"}},
		"language, code outside": {
			`<code class="language-go"><pre>a</pre></code>`, "a", []string{"pre[a]go"},
		},
		"inline code has no language": {`<code class="language-go">a</code>`, "a", []string{"code[a]"}},
		"quote":                       {"<blockquote>a\nb</blockquote>c", "a\nbc", []string{"quote[a\nb]"}},
		"expandable quote":            {"<blockquote expandable>a</blockquote>", "a", []string{"expandable[a]"}},
		"expandable with a value":     {`<blockquote expandable="">a</blockquote>`, "a", []string{"expandable[a]"}},
		"link": {
			`<a href="https://example.com/?a=1&amp;b=2">x</a>`, "x", []string{"text_url[x]https://example.com/?a=1&b=2"},
		},
		"link in single quotes": {`<a href='https://example.com/"'>x</a>`, "x", []string{`text_url[x]https://example.com/"`}},
		"link without quotes":   {"<a href=example.com>x</a>", "x", []string{"text_url[x]http://example.com/"}},
		"link from its text":    {"<a>example.com</a>", "example.com", []string{"text_url[example.com]http://example.com/"}},
		"mention":               {`<a href="tg://user?id=123">x</a>`, "x", []string{"mention[x]123"}},
		"custom emoji":          {`<tg-emoji emoji-id="5">` + robot + `</tg-emoji>`, robot, []string{"custom_emoji[" + robot + "]5"}},
		"date": {
			`<tg-time unix="1647531900" format="wDT">x</tg-time>`, "x",
			[]string{"date[x]1647531900 r=false t=false T=true d=false D=true w=true"},
		},
		"date without a format": {
			`<tg-time unix="1647531900">x</tg-time>`, "x",
			[]string{"date[x]1647531900 r=false t=false T=false d=false D=false w=false"},
		},
		"relative date": {
			`<tg-time unix="1" format="r">x</tg-time>`, "x",
			[]string{"date[x]1 r=true t=false T=false d=false D=false w=false"},
		},

		"named entities":               {"&lt;b&gt; &amp;amp; &quot;", `<b> &amp; "`, nil},
		"numeric entities":             {"&#65;&#10;&#x42;&#X1f600;", "A\nB\U0001F600", nil},
		"entities without a semicolon": {"&lt.&#65 &ltx", "<.A &ltx", nil},
		"unknown entities": {
			"&nbsp;&copy; AT&T & co &#0; &#12345678; &#x110000;", "&nbsp;&copy; AT&T & co &#0; &#12345678; &#x110000;", nil,
		},
		"offsets in UTF-16": {
			robot + "&#x1f600;<b>" + robot + "</b>", robot + "\U0001F600" + robot, []string{"bold[" + robot + "]"},
		},
		"case of tag names":  {"<B>a</b>", "a", []string{"bold[a]"}},
		"nameless end tag":   {"<b>a</>", "a", []string{"bold[a]"}},
		"blanks in tags":     {"<b >a</b >", "a", []string{"bold[a]"}},
		"unknown attributes": {`<b id="x" y>a</b>`, "a", []string{"bold[a]"}},
		"carriage returns": {
			"\r" + robot + "\r<b>\r" + robot + "\r\na\r</b>\r<i>" + robot + "</i>\r", robot + robot + "\na" + robot,
			[]string{"bold[" + robot + "\na]", "italic[" + robot + "]"},
		},
		"carriage returns as entities": {
			"<b>a&#13;&#10;b&#xD;</b><i>&#13;</i>", "a\nb", []string{"bold[a\nb]"},
		},
		"carriage returns in code": {
			robot + "\r<code>\ra\r</code><b>\r<pre>a\rb\r</pre>\rc</b>", robot + "aabc",
			[]string{"code[a]", "pre[ab]", "bold[c]"},
		},
		"nothing but carriage returns in code": {"a<code>\r</code><pre>\r</pre><u>\r</u>b", "ab", nil},
		"carriage returns in code with a language": {
			"<pre><code class=\"language-go\">\ra\r</code></pre>", "a", []string{"pre[a]go"},
		},
		"carriage returns next to an emoji": {
			"\r<tg-emoji emoji-id=\"5\">\r" + robot + "\r</tg-emoji>\ra", robot + "a", []string{"custom_emoji[" + robot + "]5"},
		},
		"carriage return between attributes": {"<a\rhref='example.com'\r>\rx</a\r>", "x", []string{"text_url[x]http://example.com/"}},
		"href, then one without a value":     {`<a href="example.com" href>x</a>`, "x", []string{"text_url[x]http://example.com/"}},
		"href twice":                         {`<a href="a.com" href="b.com">x</a>`, "x", []string{"text_url[x]http://b.com/"}},
		"language, then another class": {
			`<pre><code class="language-go" class="hl" class="tg-spoiler" class>a</code></pre>`, "a", []string{"pre[a]go"},
		},
		"spoiler, then another class": {`<span class="tg-spoiler" class="x" class="language-go">a</span>`, "a", []string{"spoiler[a]"}},
		"emoji id, then one without a value": {
			`<tg-emoji emoji-id="5" emoji-id>` + robot + `</tg-emoji>`, robot, []string{"custom_emoji[" + robot + "]5"},
		},
		"date, then attributes without values": {
			`<tg-time unix="1" format="r" format unix>x</tg-time>`, "x",
			[]string{"date[x]1 r=true t=false T=false d=false D=false w=false"},
		},
		"nothing inside": {"a<b></b><code></code>", "a", nil},

		"nested": {
			"<b>a <i>b <s>c</s></i> <u>d</u></b>", "a b c d",
			[]string{"bold[a b c d]", "italic[b c]", "strike[c]", "underline[d]"},
		},
		"same kind nested":    {"<b>a<strong>b</strong>c</b>", "abc", []string{"bold[abc]"}},
		"bold around a quote": {"<b>a<blockquote>b</blockquote></b>", "ab", []string{"bold[ab]", "quote[b]"}},
		"pre in a quote":      {"<blockquote>a<pre>b</pre></blockquote>", "ab", []string{"quote[ab]", "pre[b]"}},
		"link in a quote": {
			`<blockquote><a href="example.com">b</a></blockquote>`, "b", []string{"quote[b]", "text_url[b]http://example.com/"},
		},
		"bold in a link":         {`<a href="example.com">a<b>b</b></a>`, "ab", []string{"text_url[ab]http://example.com/", "bold[b]"}},
		"code splits its styles": {"<b>a <i>b<code>c</code></i>d</b>", "a bcd", []string{"bold[a b]", "italic[b]", "code[c]", "bold[d]"}},
		"code that is all bold":  {"<b><code>c</code></b>", "c", []string{"code[c]"}},
		"empty code splits none": {"<b>a<code></code>b</b>", "ab", []string{"bold[ab]"}},
		"date splits its styles": {
			`<b>a<tg-time unix="1">b</tg-time></b>`, "ab",
			[]string{"bold[a]", "date[b]1 r=false t=false T=false d=false D=false w=false"},
		},
	})
}

func TestParseHTML_RefusesMalformedMarkup(t *testing.T) {
	checkRefusals(t, ParseModeHTML, map[string]refusal{
		"bare less-than":         {"a\nx < y", 2, 3, "&lt;"},
		"unknown tag":            {"a <br> b", 1, 3, `unsupported tag "br"`},
		"empty spoiler":          {"a<tg-spoiler></tg-spoiler>", 1, 2, "an empty spoiler hides nothing"},
		"spoiler of blanks":      {"a<tg-spoiler> &#160;\u3000\n</tg-spoiler>", 1, 2, "an empty spoiler hides nothing"},
		"spoiler of a return":    {"a\r<tg-spoiler>\r&#13;</tg-spoiler>", 1, 3, "an empty spoiler hides nothing"},
		"return in a link text":  {"<a>a.com\r</a>", 1, 1, "its host holds a character no host has"},
		"the same as an entity":  {"<a>&#13;a.com</a>", 1, 1, "its host holds a character no host has"},
		"return in a host":       {"<a href='https://a.com\r'>a</a>", 1, 1, "its host holds a character no host has"},
		"link around a return":   {"<a href='a.com'>\r</a>", 1, 1, "has no text"},
		"return before language": {"<pre>\r<code class='language-go'>a</code></pre>", 1, 7, "cannot stand inside"},
		"empty span":             {`<span class="tg-spoiler"><b></b></span>a`, 1, 1, "an empty spoiler hides nothing"},
		"code in a spoiler":      {"<tg-spoiler><code>a</code></tg-spoiler>", 1, 13, "would not hide it"},
		"pre in a spoiler":       {"<tg-spoiler><b><pre>a</pre></b>b</tg-spoiler>", 1, 16, "would not hide it"},
		"date in a spoiler":      {`<tg-spoiler><tg-time unix="1">a</tg-time></tg-spoiler>`, 1, 13, "would not hide it"},
		"tag, not in ASCII":      {"<\u0130>a</\u0130>", 1, 1, "unsupported tag"},
		"NUL in a tag":           {"<b \x00>a</b>", 1, 1, "never ends"},
		"NUL in an end tag":      {"<b>a</b\x00>", 1, 5, "never ends"},
		"self-closing tag":       {"<b/>", 1, 1, `unsupported tag "b/"`},
		"tag cut off":            {robot + "<b", 1, 2, "never ends"},
		"tag without its end":    {"a <b>c", 1, 3, `"<b>" is never closed`},
		"crossed tags":           {"<b><i>a</b></i>", 1, 8, `expected "</i>"`},
		"alias as the end tag":   {"<b>a</strong>", 1, 5, `expected "</b>"`},
		"end without a start":    {"a</b>", 1, 2, "closes nothing"},
		"end tag cut off":        {"<b>a</b", 1, 5, "never ends"},
		"end with an attribute":  {"<b>a</b x>", 1, 5, "never ends"},
		"attribute, no name":     {"<b =x>a</b>", 1, 1, "attribute without a name"},
		"attribute cut off":      {`<a href="example.com>x</a>`, 1, 1, "never ends"},
		"attribute, bare value":  {"<a href=https://example.com>x</a>", 1, 1, "in quotes"},
		"span of another class":  {`<span class="x">a</span>`, 1, 1, "tg-spoiler"},
		"surrogate":              {"a&#xD83D;&#xDE00;", 1, 2, "surrogate"},
		"surrogate in a link":    {`<a href="example.com/&#xD83D;">x</a>`, 1, 1, "surrogate"},
		"link to nowhere":        {`<a href="foo">x</a>`, 1, 1, "link"},
		"link without a target":  {"<a>foo bar</a>", 1, 1, "link"},
		"link without a text":    {`<a href="example.com"></a>`, 1, 1, "no text"},
		"emoji without an id":    {"<tg-emoji>" + robot + "</tg-emoji>", 1, 1, "custom emoji id"},
		"emoji with a bad id":    {`<tg-emoji emoji-id="0">` + robot + `</tg-emoji>`, 1, 1, "custom emoji id"},
		"emoji on a word":        {`<tg-emoji emoji-id="5">x</tg-emoji>`, 1, 1, "one emoji"},
		"emoji on a backslash":   {`<tg-emoji emoji-id="5">\` + robot + `</tg-emoji>`, 1, 1, "one emoji"},
		"emoji on nothing":       {`<tg-emoji emoji-id="5"></tg-emoji>`, 1, 1, "no text"},
		"date without a time":    {"<tg-time>x</tg-time>", 1, 1, "unix"},
		"date with a bad format": {`<tg-time unix="1" format="rt">x</tg-time>`, 1, 1, "format"},
		"date without a text":    {`<tg-time unix="1"></tg-time>`, 1, 1, "no text"},

		"bold in code":           {"<code>a<b>b</b></code>", 1, 8, "inside inline code or a code block"},
		"code in inline code":    {"<code><code>a</code></code>", 1, 7, "inside inline code or a code block"},
		"code in part of a pre":  {"<pre>a<code>b</code></pre>", 1, 7, "inside inline code or a code block"},
		"code, then more pre":    {"<pre><code>a</code>b</pre>", 1, 1, "whole"},
		"code twice in a pre":    {"<pre><code>a</code><code>b</code></pre>", 1, 20, "inside inline code or a code block"},
		"link in a link":         {`<a href="a.example"><b><a href="b.example">x</a></b></a>`, 1, 24, "inside a link"},
		"code in a link":         {`<a href="a.example"><code>x</code></a>`, 1, 21, "inside a link"},
		"custom emoji in a link": {`<a href="a.example"><tg-emoji emoji-id="5">` + robot + `</tg-emoji></a>`, 1, 21, "inside a link"},
		"quote in a link":        {`<a href="a.example"><blockquote>x</blockquote></a>`, 1, 21, "inside a link"},
		"quote in a quote":       {"<blockquote><b><blockquote>x</blockquote></b></blockquote>", 1, 16, "inside a quote"},
		"bold in a date":         {`<tg-time unix="1"><b>x</b></tg-time>`, 1, 19, "inside a date"},
	})
}
