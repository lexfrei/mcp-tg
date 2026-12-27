package telegram

import (
	"math"
	"strings"
	"unicode"
	"unicode/utf8"
)

// What each oddity counts for when findSpoilers compares the ways to pair the
// spoiler markers of a text. They are typed, or a sum of them could overflow
// an int of 32 bits.
const (
	oddTorn        int64 = 1                 // a spoiler goes over a line break or one half of a pair around a marker
	oddTouched     int64 = 1                 // a word touches a spoiler from outside: added to oddNeighbor
	oddUnit        int64 = 1 << 20           // those two only decide between readings that are equal without them
	oddNeighbor          = 4 * oddUnit       // an edge of a spoiler has the wrong neighbor inside, or outside: see neighborOdds
	oddOperator          = 20 * oddUnit      // a marker is text and stands like an operator, as in "a || b"
	oddLoose             = 24 * oddUnit      // a marker is text anywhere else
	oddGap               = 24 * oddUnit      // a spoiler ends where a clear one begins, as in the middle of "a || b ||c||"
	oddLooseInside       = 1 * oddUnit       // it is text inside a spoiler: added to oddOperator or oddLoose
	oddUnclosed    int64 = math.MaxInt64 / 4 // no spoiler: more than any text adds up to, twice
)

// Where the search stands with regard to the spoilers.
const (
	outsideSpoiler = iota
	insideSpoiler
	spoilerStates
)

// spoilerSearch finds the least odd way to pair the markers at bars.
type spoilerSearch struct {
	text string
	read *reading
	bars []int

	// torn is what a spoiler over the text between a marker and the next
	// one weighs, by the marker.
	torn []int64
}

// spoilerStep is the least odd way to go on from a marker. With turns the
// marker opens or closes a spoiler.
type spoilerStep struct {
	odd   int64
	turns bool
}

// findSpoilers decides which "||" open and close a spoiler, before any marker
// but the backtick is paired: one that paired across the edge of a spoiler
// would leave the hidden text readable. What stands in inline code, a link or
// an autolink is no edge.
//
// Where the markers can pair in more than one way, the least odd one is taken.
func (read *reading) findSpoilers(text string) {
	if strings.Count(text, markerSpoiler) < 2 {
		return
	}

	search := spoilerSearch{text: text, read: read, bars: markersOutsideSpans(text, read)}

	if !search.pairInOrder() {
		search.weigh()

		return
	}

	for idx := 0; idx < len(search.bars); idx += 2 {
		search.addSpoiler(idx, idx+1)
	}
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
	before, _ := utf8.DecodeLastRuneInString(text[:pos])

	return unicode.IsSpace(before)
}

// behind returns the text between the marker at bars[idx] and the next one, or
// the end of the text.
func (search *spoilerSearch) behind(idx int) string {
	end := len(search.text)
	if idx+1 < len(search.bars) {
		end = search.bars[idx+1]
	}

	return search.text[search.bars[idx]+len(markerSpoiler) : end]
}

// pairInOrder reports whether the markers are spoilers one after the other
// beyond doubt, so that nothing has to be weighed: each of them has a blank
// inside both of its edges or inside none.
func (search *spoilerSearch) pairInOrder() bool {
	if len(search.bars)%2 != 0 {
		return false
	}

	for idx := 0; idx < len(search.bars); idx += 2 {
		inner := search.behind(idx)
		first, _ := utf8.DecodeRuneInString(inner)
		last, _ := utf8.DecodeLastRuneInString(inner)
		blank := unicode.IsSpace(first)

		if strings.TrimSpace(inner) == "" || blank != unicode.IsSpace(last) || (blank && search.read.linkText) {
			return false
		}
	}

	return true
}

// addSpoiler notes the spoiler between the markers at bars[open] and
// bars[closing].
func (search *spoilerSearch) addSpoiler(open, closing int) {
	pos := search.bars[open]
	search.read.spoilers[len(search.text)-pos] = search.bars[closing] + len(markerSpoiler) - pos
}

// weigh finds the least odd steps from the last marker to the first and notes
// the spoilers on them.
func (search *spoilerSearch) weigh() {
	search.torn = tornBetween(search.text, search.bars, search.read)
	steps := make([][spoilerStates]spoilerStep, len(search.bars)+1)
	steps[len(search.bars)][insideSpoiler].odd = oddUnclosed

	for idx := len(search.bars) - 1; idx >= 0; idx-- {
		for state := range spoilerStates {
			stay := search.stay(idx, state) + steps[idx+1][state].odd
			turn := search.turn(idx, state) + steps[idx+1][insideSpoiler-state].odd

			steps[idx][state] = spoilerStep{odd: min(stay, turn), turns: turn <= stay}
		}
	}

	state, open := outsideSpoiler, 0

	for idx := range search.bars {
		if !steps[idx][state].turns {
			continue
		}

		if state == insideSpoiler {
			search.addSpoiler(open, idx)
		}

		state, open = insideSpoiler-state, idx
	}
}

// tornBetween returns for each marker at bars how many line breaks and halves
// of pairs around a marker stand between it and the next one.
func tornBetween(text string, bars []int, read *reading) []int64 {
	torn := make([]int64, len(bars))
	halves := pairsAroundBars(text, read)

	for idx, pos := range bars {
		end := len(text)
		if idx+1 < len(bars) {
			end = bars[idx+1]
		}

		for at := pos; at < end; at++ {
			if text[at] == '\n' || halves[at] {
				torn[idx]++
			}
		}
	}

	return torn
}

// stay weighs the marker at bars[idx] as text.
func (search *spoilerSearch) stay(idx, state int) int64 {
	odd := oddLoose
	if isOperator(search.text, search.bars[idx]) {
		odd = oddOperator
	}

	if state == insideSpoiler {
		odd += oddLooseInside + search.torn[idx]*oddTorn
	}

	return odd
}

// turn weighs the marker at bars[idx] as the one that opens or closes a
// spoiler. One that holds only blanks hides nothing, and in the text of a link
// the markers have to touch what they hide, as all the others do there.
func (search *spoilerSearch) turn(idx, state int) int64 {
	before, _ := utf8.DecodeLastRuneInString(search.text[:search.bars[idx]])
	after, _ := utf8.DecodeRuneInString(search.text[search.bars[idx]+len(markerSpoiler):])

	outer, inner := before, after
	if state == insideSpoiler {
		outer, inner = after, before
	}

	empty := state == outsideSpoiler && idx+1 < len(search.bars) && strings.TrimSpace(search.behind(idx)) == ""
	if empty || (unicode.IsSpace(inner) && search.read.linkText) {
		return oddUnclosed
	}

	odd := neighborOdds(outer, inner, state)
	if state == outsideSpoiler {
		odd += search.torn[idx] * oddTorn
	} else if search.beginsClearSpoiler(idx, before) {
		odd += oddGap
	}

	return odd
}

// neighborOdds weighs the characters on both sides of a spoiler's edge. Wrong
// ones are a blank inside, a word outside, and a spoiler that begins with the
// end of a phrase.
func neighborOdds(outer, inner rune, state int) int64 {
	var odd int64

	if unicode.IsSpace(inner) || (state == outsideSpoiler && endsPhrase(inner)) {
		odd += oddNeighbor
	}

	if inWord(outer) {
		odd += oddNeighbor + oddTouched
	}

	return odd
}

// beginsClearSpoiler reports whether the marker at bars[idx], which follows
// before, opens a spoiler with no blank inside its edges and no word outside
// them. Where a phrase ends right before or behind the marker, it closes one
// instead.
func (search *spoilerSearch) beginsClearSpoiler(idx int, before rune) bool {
	if inWord(before) || endsPhrase(before) || idx+1 == len(search.bars) {
		return false
	}

	inner := search.behind(idx)
	first, _ := utf8.DecodeRuneInString(inner)
	last, _ := utf8.DecodeLastRuneInString(inner)
	behind, _ := utf8.DecodeRuneInString(search.text[search.bars[idx+1]+len(markerSpoiler):])

	return inner != "" && !unicode.IsSpace(first) && !endsPhrase(first) && !unicode.IsSpace(last) && !inWord(behind)
}

// endsPhrase reports whether char is punctuation that stands behind a phrase
// and not before one.
func endsPhrase(char rune) bool {
	return strings.ContainsRune(".,;:!?…)]}»”", char)
}

// isOperator reports whether the marker at pos stands between two words, as in
// "a||b", or between blanks with text behind them on its line.
func isOperator(text string, pos int) bool {
	before, after := text[:pos], text[pos+len(markerSpoiler):]
	last, _ := utf8.DecodeLastRuneInString(before)
	first, _ := utf8.DecodeRuneInString(after)

	if inWord(last) && inWord(first) {
		return true
	}

	left, right := strings.TrimRight(before, targetBlank), strings.TrimLeft(after, targetBlank)

	return left != "" && right != "" && left != before && right != after &&
		!strings.HasSuffix(left, "\n") && !strings.HasPrefix(right, "\n")
}

// pairsAroundBars returns where the markers stand that would pair around a "||"
// if there were no spoilers. It is a hint for findSpoilers, so runs pair only
// with their like and nesting is ignored.
func pairsAroundBars(text string, read *reading) map[int]bool {
	halves := map[int]bool{}
	opened := map[string]int{}

	for pos := 0; pos < len(text); {
		if end := skipSpan(text, pos, read); end > pos {
			pos = end

			continue
		}

		if strings.IndexByte("*_~", text[pos]) == -1 {
			pos++

			continue
		}

		run := text[pos : pos+runLength(text[pos:])]
		opens, closes := mayPair(text, pos, len(run))

		open, isOpen := opened[run]
		if isOpen && closes {
			if strings.Contains(text[open:pos], markerSpoiler) {
				halves[open], halves[pos] = true, true
			}

			delete(opened, run)
		} else if opens {
			opened[run] = pos
		}

		pos += len(run)
	}

	return halves
}

// mayPair reports whether the run of markers at pos could open a pair, and
// whether it could close one.
//
//nolint:gocritic // unnamedResult conflicts with nonamedreturns linter.
func mayPair(text string, pos, width int) (bool, bool) {
	before, _ := utf8.DecodeLastRuneInString(text[:pos])
	after, _ := utf8.DecodeRuneInString(text[pos+width:])

	if text[pos] == '_' && inWord(before) && inWord(after) {
		return false, false
	}

	return !unicode.IsSpace(after), !unicode.IsSpace(before)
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
