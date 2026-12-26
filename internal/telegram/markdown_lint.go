package telegram

import (
	"regexp"
	"slices"
	"strings"
	"sync"
)

// unescaped matches what may stand before a marker that no backslash
// escapes: an even run of them escapes only itself.
const unescaped = `(?:^|[^\\])(?:\\\\)*`

// angleOpen and linkTitle match what may surround the address in a link
// target, and emojiURL the address of a custom emoji.
const (
	angleOpen = `(?:[ \t]*<)`
	emojiURL  = `tg://emoji\?id=[^)\s]*`
	linkTitle = `(?:[ \t]+(?:"(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])*'))?[ \t]*`
)

// markdownHints compiles conservative approximations of the constructs
// ParseMarkdown would transform. Precision over recall: single
// *italic* / _italic_ emphasis and > quotes are deliberately excluded
// as too false-positive-prone in ordinary prose (multiplication,
// snake_case, quoted replies). Doubled markers require
// non-whitespace-flanked content, AND the opening marker must start a
// word (line start or whitespace before it) — CommonMark's left-flanking
// rule in miniature. Without that second half the lint fired on code:
// "(a||b)", "2**3**2" and the Go generic "Foo[T](x)" all look like
// spoilers, bold and a link when scanned naively, and code is the most
// common thing anyone pastes into Telegram. Note that __init__ IS a
// true positive
// by design — the parser really would underline "init" in commonmark
// mode — and allowRawMarkdown is the documented escape.
//
// 4-space indented code blocks are also excluded even though the
// parser supports them: indentation is how people paste logs and
// stack traces, which would make the lint fire on ordinary plain
// sends far too often.
//
//nolint:gochecknoglobals // compile the hint set once, not on every plain-mode send.
var markdownHints = sync.OnceValue(func() []*regexp.Regexp {
	// (?m)(?:^|\s) — the opening marker must start a word.
	return []*regexp.Regexp{
		regexp.MustCompile(`(?m)(?:^|\s)\*{2,3}[^\s*](?:[^*\n]*[^\s*])?\*\*`),                                               // bold
		regexp.MustCompile(`(?m)(?:^|\s)~~\S(?:[^~\n]*\S)?~~`),                                                              // strikethrough
		regexp.MustCompile(`(?m)(?:^|\s)\|\|\S(?:[^|\n]*\S)?\|\|`),                                                          // spoiler
		regexp.MustCompile(`(?m)(?:^|\s)\[[^\]\n]+\]\((?:` + angleOpen + `(?:\\.|[^<>\\\n])+>|[^)\s]+)` + linkTitle + `\)`), // [text](url)
		regexp.MustCompile(unescaped + `<https?://[^>\s]+>`),                                                                // <autolink>
		// Custom emoji. With the angle bracket left open it is a link, unless it
		// has no text.
		regexp.MustCompile(`!\[[^\]\n]*\]\((?:` + angleOpen + `tg://emoji\?id=(?:\\.|[^<>\\\n])*>|` + emojiURL + `)` + linkTitle + `\)`),
		regexp.MustCompile(`!\[[^\]\n]+\]\(` + angleOpen + emojiURL + linkTitle + `\)`),
	}
})

// The parser has two readings of a text, and these hints differ between
// them. In one that may hold a spoiler, "__a__b" is an underline and code
// ends at the next backtick; in any other, code ends at a run of as many
// backticks as it began with.
//
//nolint:gochecknoglobals // compiled once, like the hint set.
var (
	maySpoilerHints = sync.OnceValue(func() []*regexp.Regexp {
		return []*regexp.Regexp{
			regexp.MustCompile(unescaped + "`(?:\\\\.|[^`\\\\\n])+`"),
			regexp.MustCompile(`(?m)(?:^|\s)__\S(?:[^_\n]*\S)?__`),
		}
	})
	noSpoilerHints = sync.OnceValue(func() []*regexp.Regexp {
		// runStart matches what may stand before a whole run of backticks.
		const runStart = "(?:(?:^|[^`\\\\])(?:\\\\.)*|`(?:\\\\.)+)"

		return []*regexp.Regexp{
			regexp.MustCompile(runStart + "`(?:(?:``)?(?:\\\\.|[^`\\\\\n]))+`(?:$|[^`])"),
			regexp.MustCompile(runStart + "``[^`](?:`?[^`])*``(?:$|[^`])"),
			regexp.MustCompile(`(?m)(?:^|\s)_{2,3}[^\s_](?:[^_\n]*[^\s_])?__+(?:$|[^_\p{L}\p{N}\p{Mn}\p{Mc}])`),
		}
	})
)

// LooksLikeMarkdown reports whether text contains constructs the
// CommonMark parser would transform, so a plain-mode send can be
// flagged before the formatting silently ships as literal characters.
// Fences are matched by bare substring — the same aggressiveness
// ParseMarkdown's own fence scanner has.
func LooksLikeMarkdown(text string) bool {
	if strings.Contains(text, "```") || strings.Contains(text, "~~~") {
		return true
	}

	hints := noSpoilerHints()
	if mayHoldSpoiler(text) {
		hints = maySpoilerHints()
	}

	return slices.ContainsFunc(slices.Concat(markdownHints(), hints), func(hint *regexp.Regexp) bool {
		return hint.MatchString(text)
	})
}
