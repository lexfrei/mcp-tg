package telegram

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// findSpoilers decides which "||" open and close a spoiler, before any marker
// but the backtick is paired: one that paired across the edge of a spoiler
// would leave the hidden text readable. What stands in inline code, a link or
// an autolink is no edge.
//
// Two markers pair. More of them are only read if they can be paired in one
// way, see tightPairs: a wrong guess sends hidden text readable, so the others
// are left for ValidateMarkdown to refuse.
func (read *reading) findSpoilers(text string) {
	if strings.Count(text, markerSpoiler) < 2 {
		return
	}

	bars := markersOutsideSpans(text, read)

	switch {
	case len(bars) < 2:
	case len(bars) == 2:
		if read.pairsAlone(text, bars[0], bars[1]) {
			read.addSpoiler(text, bars[0], bars[1])
		}
	default:
		pairs, certain := tightPairs(text, bars)
		if !certain {
			read.notes = append(read.notes, unclearBars(text, bars))
		}

		if looksHidden(text, bars) {
			read.notes = append(read.notes, rawEntity{kind: kindSpoilerMarks})
		}

		for _, pair := range pairs {
			read.addSpoiler(text, pair[0], pair[1])
		}
	}
}

// addSpoiler notes the spoiler between the markers at open and closing.
func (read *reading) addSpoiler(text string, open, closing int) {
	read.spoilers[len(text)-open] = closing + len(markerSpoiler) - open
}

// pairsAlone reports whether the only two markers of a text make a spoiler. One
// that holds only blanks hides nothing, and in the text of a link the markers
// have to touch what they hide, as all the others do there.
func (read *reading) pairsAlone(text string, open, closing int) bool {
	inner := text[open+len(markerSpoiler) : closing]

	return strings.TrimSpace(inner) != "" && (!read.linkText || !hasBlankEdge(inner))
}

// tightPairs returns the spoilers between the markers at bars, if there is
// exactly one way to take tight pairs of neighbors out of them that leaves no
// more than one marker. The one left over is text.
//
// With an even number of markers that takes all the pairs in order. With an odd
// one, the marker left over has tight pairs alone on both of its sides, so the
// pairs that can be taken from the start and those from the end tell where it
// can stand: in one place if together they are as many as needed, in none if
// they are fewer, and in several if they are more. One that may belong to a
// spoiler with its neighbor is not taken for text either.
func tightPairs(text string, bars []int) ([][2]int, bool) {
	need, odd := len(bars)/2, len(bars)%2
	front, back := tightRun(text, bars, 0, 2), 0

	if odd == 1 {
		back = tightRun(text, bars, len(bars)-2, -2)
	}

	if front+back != need || (odd == 1 && pairsWithNeighbor(text, bars, 2*front)) {
		return nil, false
	}

	pairs := make([][2]int, 0, need)

	for idx := range need {
		first := 2 * idx
		if idx >= front {
			first++
		}

		pairs = append(pairs, [2]int{bars[first], bars[first+1]})
	}

	return pairs, true
}

// tightRun counts the tight pairs one after the other: that of bars[first] and
// the marker behind it, then the one step markers further, and so on.
func tightRun(text string, bars []int, first, step int) int {
	run := 0
	for run < len(bars)/2 && isTight(text, bars[first+run*step], bars[first+run*step+1]) {
		run++
	}

	return run
}

// pairsWithNeighbor reports whether the marker at bars[left], which the tight
// pairs leave over, may belong to a spoiler with the marker next to it. The
// sign of it is a pair whose first marker is more like an end, see
// looksLikeEnd: "||a ||, b||" hides the a, and "||, (b)|| a||" the second one.
func pairsWithNeighbor(text string, bars []int, left int) bool {
	if left+2 < len(bars) && looksLikeEnd(text, bars[left+1]) &&
		mayPair(text, bars[left], bars[left+1], bars[left+1]) && mayEnd(text, bars[left+1]) {
		return true
	}

	return left >= 2 && looksLikeEnd(text, bars[left-2]) &&
		mayPair(text, bars[left-1], bars[left], bars[left-2]) && mayBegin(text, bars[left-1])
}

// looksLikeEnd reports whether what follows the marker at pos rather belongs
// behind a spoiler than in it: punctuation that ends a phrase, or a dash, quote
// or emoji that nothing but a blank or such punctuation follows. In `||"a"||`
// the quote opens the hidden text.
func looksLikeEnd(text string, pos int) bool {
	behind := text[pos+len(markerSpoiler):]

	char, size := utf8.DecodeRuneInString(behind)
	if endsPhrase(char) {
		return true
	}

	if !unicode.In(char, unicode.Pd, unicode.Pf, unicode.So, unicode.Sk) && !strings.ContainsRune(`"'`, char) {
		return false
	}

	next, _ := utf8.DecodeRuneInString(behind[size:])

	return behind[size:] == "" || unicode.IsSpace(next) || endsPhrase(next)
}

// mayPair reports whether the markers at open and closing can hide what is
// between them. If a blank is inside of one, no word may stand right outside of
// them. Both may have a blank inside only if the marker at end is clearly one,
// with a blank behind its punctuation: "|| a ||, b||", but not "a || b ||...c||".
func mayPair(text string, open, closing, end int) bool {
	if unicode.IsSpace(runeBehind(text, open)) && blankBefore(text, closing) {
		behind := strings.TrimLeftFunc(text[end+len(markerSpoiler):], endsPhrase)
		if first, _ := utf8.DecodeRuneInString(behind); !unicode.IsSpace(first) {
			return false
		}
	}

	glued := !hasBlankEdge(text[open+len(markerSpoiler) : closing])

	return glued || (!touchesWord(runeBefore(text, open)) && !touchesWord(runeBehind(text, closing)))
}

// mayEnd reports whether the marker at pos can be the end of a spoiler. It
// cannot if only marks that open something are between it and a blank, as in
// "a (||".
func mayEnd(text string, pos int) bool {
	before := strings.TrimRightFunc(text[:pos], func(char rune) bool {
		return unicode.In(char, unicode.Ps, unicode.Pi) || strings.ContainsRune(eitherSide, char)
	})
	last, _ := utf8.DecodeLastRuneInString(before)

	return len(before) == pos || (before != "" && !unicode.IsSpace(last))
}

// mayBegin is mayEnd for the start of a spoiler, which `||" a` is not.
func mayBegin(text string, pos int) bool {
	behind := text[pos+len(markerSpoiler):]
	rest := strings.TrimLeftFunc(behind, func(char rune) bool {
		return endsPhrase(char) || unicode.In(char, unicode.Pe, unicode.Pf) || strings.ContainsRune(eitherSide, char)
	})
	first, _ := utf8.DecodeRuneInString(rest)

	return len(rest) == len(behind) || (rest != "" && !unicode.IsSpace(first))
}

// eitherSide has the quotes and style markers that open and close alike.
const eitherSide = `"'*_~`

func runeBefore(text string, pos int) rune {
	char, _ := utf8.DecodeLastRuneInString(text[:pos])

	return char
}

// runeBehind returns the character behind the marker at pos.
func runeBehind(text string, pos int) rune {
	char, _ := utf8.DecodeRuneInString(text[pos+len(markerSpoiler):])

	return char
}

// isTight reports whether the markers at open and closing hold a text with no
// blank at its edges and have no word right outside of them.
func isTight(text string, open, closing int) bool {
	inner := text[open+len(markerSpoiler) : closing]

	return inner != "" && !hasBlankEdge(inner) && !touchesWord(runeBefore(text, open)) && !touchesWord(runeBehind(text, closing))
}

func hasBlankEdge(inner string) bool {
	first, _ := utf8.DecodeRuneInString(inner)
	last, _ := utf8.DecodeLastRuneInString(inner)

	return unicode.IsSpace(first) || unicode.IsSpace(last)
}

// touchesWord reports whether char, right outside of a spoiler, is a letter or
// digit that tells its marker stands in a word. In a script without blanks it
// tells nothing.
func touchesWord(char rune) bool {
	return inWord(char) && !inSpacelessScript(char)
}

// inSpacelessScript reports whether char belongs to a script that puts no blank
// between two words. Chinese is written in Han, Japanese in Han and the two
// kana. Those share the prolonged sound mark, so Unicode counts neither of its
// two widths to a script. Thai, Lao, Khmer and Myanmar take a dictionary to
// break a line (UAX #14, class SA, whose rarer scripts are left out). Korean
// has blanks.
func inSpacelessScript(char rune) bool {
	return char == 'ー' || char == 'ｰ' || unicode.In(
		char, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Thai, unicode.Lao, unicode.Khmer, unicode.Myanmar,
	)
}

// Kinds that convert to no entity. kindUnclearBars stands for spoiler markers
// that do not pair for certain, which ValidateMarkdown refuses, and
// kindSpoilerMarks for three or more markers that make a plain text look like
// markdown, whatever the parser reads in them.
const (
	kindUnclearBars  = "unclear_bars"
	kindSpoilerMarks = "spoiler_marks"
)

// unclearBars returns the entity for the markers at bars, with the source from
// the first to the last of them.
func unclearBars(text string, bars []int) rawEntity {
	shown := text[bars[0] : bars[len(bars)-1]+len(markerSpoiler)]

	return rawEntity{kind: kindUnclearBars, extra: strings.ReplaceAll(shown, string(preHolder), "```…```")}
}

// looksHidden reports whether some of the markers at bars look like the two of
// a spoiler: one begins a word, and one behind it has no blank before it.
func looksHidden(text string, bars []int) bool {
	last, scanned, opened := utf8.RuneError, 0, false

	for _, pos := range bars {
		if opened && !blankBefore(text, pos) {
			return true
		}

		if between := strings.TrimRight(text[scanned:pos], "*_~|"); between != "" {
			last, _ = utf8.DecodeLastRuneInString(between)
		}

		begins := last == utf8.RuneError || unicode.IsSpace(last) || inSpacelessScript(last)
		touches := !unicode.IsSpace(runeBehind(text, pos)) && !strings.HasPrefix(text[pos+len(markerSpoiler):], markerSpoiler)

		scanned, opened = pos, opened || (begins && touches)
	}

	return false
}

// markersOutsideSpans returns where the "||" stand that are in no code span,
// link or autolink. One that begins inside a spoiler and holds its end is read
// as text, or "||it`s a|| it`s" would show the a.
func markersOutsideSpans(text string, read *reading) []int {
	var bars []int

	for pos := 0; pos < len(text); {
		if strings.HasPrefix(text[pos:], markerSpoiler) {
			bars = append(bars, pos)
			pos += len(markerSpoiler)

			continue
		}

		end := max(pos+1, skipSpan(text, pos, read))

		if len(bars)%2 == 1 && holdsSpoilerEnd(text, bars[len(bars)-1], pos, end, read) {
			read.literal[len(text)-pos] = true
			end = pos + runLength(text[pos:])
		}

		pos = end
	}

	return bars
}

// holdsSpoilerEnd reports whether the spoiler that opens at open ends at the
// first marker in the span text[pos:end]. That marker has a blank before it if
// the spoiler begins with one, and is none in "`||`" and "`||a||`".
func holdsSpoilerEnd(text string, open, pos, end int, read *reading) bool {
	first := pos + strings.Index(text[pos:end], markerSpoiler)
	if first < pos || beginsWithMarker(text, pos, first) {
		return false
	}

	before, _ := utf8.DecodeLastRuneInString(text[:open])
	after, _ := utf8.DecodeRuneInString(text[open+len(markerSpoiler):])
	blank := unicode.IsSpace(after)

	if (blank && (inWord(before) || endsPhrase(before))) || blankBefore(text, first) != blank {
		return false
	}

	behind, _ := utf8.DecodeRuneInString(text[first+len(markerSpoiler):])
	operators := inWord(before) && inWord(behind) // as in "a||b `x||y`"

	return isStray(text, pos, blank) || (!operators && !endsBehind(text, end, blank, read))
}

// beginsWithMarker reports whether the marker at first is what the code span at
// pos begins with, and not the end of a spoiler with a backtick before it.
func beginsWithMarker(text string, pos, first int) bool {
	behind, _ := utf8.DecodeRuneInString(text[first+len(markerSpoiler):])

	return first == pos+runLength(text[pos:]) && (inWord(behind) || behind == rune(markerCode[0]))
}

// isStray reports whether what begins at pos is hardly meant as a code span or
// a link: a backtick in a word or before a blank, or a bracket in a spoiler
// with blanks inside its edges.
func isStray(text string, pos int, blank bool) bool {
	if text[pos] != markerCode[0] {
		return blank
	}

	before, _ := utf8.DecodeLastRuneInString(text[:pos])
	after, _ := utf8.DecodeRuneInString(text[pos+runLength(text[pos:]):])

	return inWord(before) || unicode.IsSpace(after)
}

// endsBehind reports whether the markers from pos on leave one for the end of a
// spoiler that is open there, as in "||use `x|| y` b||", and the first of them
// looks like it.
func endsBehind(text string, pos int, blank bool, read *reading) bool {
	first, count := 0, 0

	for pos < len(text) {
		if !strings.HasPrefix(text[pos:], markerSpoiler) {
			pos = max(pos+1, skipSpan(text, pos, read))

			continue
		}

		if count == 0 {
			first = pos
		}

		count++
		pos += len(markerSpoiler)
	}

	if count%2 == 0 {
		return false
	}

	after, _ := utf8.DecodeRuneInString(text[first+len(markerSpoiler):])

	return blankBefore(text, first) == blank && !inWord(after)
}

func blankBefore(text string, pos int) bool {
	return unicode.IsSpace(runeBefore(text, pos))
}

// endsPhrase reports whether char is punctuation that stands behind a phrase
// and not before one.
func endsPhrase(char rune) bool {
	return strings.ContainsRune(".,;:!?…)]}»”", char)
}

// skipSpan returns the position after what begins at pos and holds no markers
// of its own, or pos.
func skipSpan(text string, pos int, read *reading) int {
	if end := skipVerbatim(text, pos, read); end > pos {
		return end
	}

	return skipLink(text, pos, read)
}

// spoilerEnd returns the position after the spoiler that opens at pos, or pos.
func (read *reading) spoilerEnd(text string, pos int) int {
	return pos + read.spoilers[read.tail+len(text)-pos]
}

// writeSpoiler writes the spoiler between pos and end.
func writeSpoiler(
	text string, pos, end int, read *reading,
	result *strings.Builder, entities *[]rawEntity,
) {
	inner := text[pos+len(markerSpoiler) : end-len(markerSpoiler)]
	start := utf16Len(result.String())

	writeMarkerContent(inner, start, read.inside(len(text)-end+len(markerSpoiler)), result, entities)

	*entities = append(*entities, rawEntity{
		start: start, length: utf16Len(result.String()) - start, kind: EntityTypeSpoiler,
	})
}
