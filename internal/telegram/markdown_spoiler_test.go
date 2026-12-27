package telegram

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

func TestParseMarkdown_ASpoilerWinsOverWhatCrossesItsEdge(t *testing.T) {
	checkMarkerCases(t, []markerCase{
		{"cyrillic underscores", "файл_а ||секрет_б||", "файл_а секрет_б", []string{"spoiler[секрет_б]"}},
		{"doubled underscores in words", "x__a ||b__y||", "x__a b__y", []string{"spoiler[b__y]"}},
		{"asterisk", "*a ||SECRET*||", "*a SECRET*", []string{"spoiler[SECRET*]"}},
		{"product", "2 * 3 ||SECRET * x||", "2 * 3 SECRET * x", []string{"spoiler[SECRET * x]"}},
		{"underscore", "a _b ||SECRET_ x||", "a _b SECRET_ x", []string{"spoiler[SECRET_ x]"}},
		{"bold", "**a ||SECRET** x||", "**a SECRET** x", []string{"spoiler[SECRET** x]"}},
		{"underline", "__a ||SECRET__ x||", "__a SECRET__ x", []string{"spoiler[SECRET__ x]"}},
		{"strike", "~~a ||SECRET~~ x||", "~~a SECRET~~ x", []string{"spoiler[SECRET~~ x]"}},
		{"opened inside, closed after", "||SECRET *x|| y*", "SECRET *x y*", []string{"spoiler[SECRET *x]"}},
		{"backtick opened inside", "||SECRET ` x|| y `", "SECRET ` x y `", []string{"spoiler[SECRET ` x]"}},
		{"from one spoiler into the next", "||a *b|| c ||d* e||", "a *b c d* e", []string{"spoiler[a *b]", "spoiler[d* e]"}},
		{"backtick inside, code behind", "||it`s SECRET|| use `ls`", "it`s SECRET use ls", []string{"spoiler[it`s SECRET]", "code[ls]"}},
		{"spaced, backtick inside", "|| it`s SECRET || it`s", " it`s SECRET  it`s", []string{"spoiler[ it`s SECRET ]"}},
		{"behind a word, backtick inside", "パスは||pa`ss||です。`ls`", "パスはpa`ssです。ls", []string{"spoiler[pa`ss]", "code[ls]"}},
		{"two of them", "а||b`c||д||e`f||", "аb`cдe`f", []string{"spoiler[b`c]", "spoiler[e`f]"}},
		{"behind a word, link inside", "は||a [b|| c](https://a.b)", "はa [b c](https://a.b)", []string{"spoiler[a [b]"}},
		{"two backticks opened inside", "||SECRET `` x|| y ``", "SECRET `` x y ``", []string{"spoiler[SECRET `` x]"}},
		{"backtick inside, bars in code behind", "||it`s c|| `a || b`", "it`s c a || b", []string{"spoiler[it`s c]", "code[a || b]"}},
		{"bracket inside", "||SECRET [x|| y](https://a.b)", "SECRET [x y](https://a.b)", []string{"spoiler[SECRET [x]"}},
		{"target inside", "||a [b](SECRET|| y)", "a [b](SECRET y)", []string{"spoiler[a [b](SECRET]"}},
		{"address inside", "||SECRET <https://a.b/x||y>", "SECRET <https://a.b/xy>", []string{"spoiler[SECRET <https://a.b/x]"}},
		{"backticks in two spoilers", "||a ` b|| c ||d ` e||", "a ` b c d ` e", []string{"spoiler[a ` b]", "spoiler[d ` e]"}},
		{"spaced, with a backtick", "a || `b ||c`", "a  `b c`", []string{"spoiler[ `b ]"}},
		{"beside bars in code", "`x || y` || SECRET `` z ||``", "x || y  SECRET `` z ``", []string{"code[x || y]", "spoiler[ SECRET `` z ]"}},
		{"pairs on both sides", "*a ||b *c* d|| e*", "a b c d e", []string{"italic[a b c d e]", "spoiler[b c d]", "italic[c]"}},
	})
}

// What opens first wins, and a spoiler that begins in code or in a link is
// none.
func TestParseMarkdown_CodeThatOpensBeforeASpoilerKeepsItsBars(t *testing.T) {
	checkMarkerCases(t, []markerCase{
		{"backtick", "a ` b ||c ` d||", "a  b ||c  d||", []string{"code[ b ||c ]"}},
		{"two backticks", "a `` b ||c `` d||", "a b ||c d||", []string{"code[b ||c]"}},
		{"link text", "[a ||b](https://a.b) c||", "a ||b c||", []string{"url[a ||b]https://a.b"}},
		{"link target", "[a](https://a.b/||c) d||", "a d||", []string{"url[a]https://a.b/||c"}},
		{"address", "<https://a.b/||c> d||", "https://a.b/||c d||", []string{"url[https://a.b/||c]https://a.b/||c"}},
		{"code before a loose one", "run `a || b` || exit", "run a || b || exit", []string{"code[a || b]"}},
		{"an operator before code", "a||b `x||y`", "a||b x||y", []string{"code[x||y]"}},
		{"code inside a spoiler", "||use `x||y` z||", "use x||y z", []string{"spoiler[use x||y z]", "code[x||y]"}},
		{"code with a pair inside a spoiler", "||use `||x||` z||", "use ||x|| z", []string{"spoiler[use ||x|| z]", "code[||x||]"}},
		{"link inside a spoiler", "||a [b](https://a.b/x||y) c||", "a b c", []string{"spoiler[a b c]", "url[b]https://a.b/x||y"}},
	})
}

func TestParseMarkdown_AMarkerOnOneSideOfASpoilerStillFormats(t *testing.T) {
	checkMarkerCases(t, []markerCase{
		{"around", "*a ||b|| c*", "a b c", []string{"italic[a b c]", "spoiler[b]"}},
		{"inside", "||a *b* c||", "a b c", []string{"spoiler[a b c]", "italic[b]"}},
		{"right around", "**||a||**", "a", []string{"spoiler[a]", "bold[a]"}},
		{"code inside", "||a `b` c||", "a b c", []string{"spoiler[a b c]", "code[b]"}},
		{"link around", "[a ||b|| c](https://example.com)", "a b c", []string{"url[a b c]https://example.com", "spoiler[b]"}},
		{"link text", "[*a ||b* c||](https://example.com)", "*a b* c", []string{"url[*a b* c]https://example.com", "spoiler[b* c]"}},
		{"bullets", "* a\n* ||b||", "* a\n* b", []string{"spoiler[b]"}},
		{"blanks", "name: _____ date: _____ ||b||", "name: _____ date: _____ b", []string{"spoiler[b]"}},
		{"identifiers", "x__a__y and имя_a_б ||b||", "x__a__y and имя_a_б b", []string{"spoiler[b]"}},
		{
			"address in angle brackets", "_see <https://example.com/x_> now_ ||h||", "see https://example.com/x_ now h",
			[]string{"italic[see https://example.com/x_ now]", "url[https://example.com/x_]https://example.com/x_", "spoiler[h]"},
		},
	})
}

func TestParseMarkdown_BarsThatAreNoSpoilerEdge(t *testing.T) {
	checkMarkerCases(t, []markerCase{
		{"in code before a spoiler", "`x || y` ||SECRET||", "x || y SECRET", []string{"code[x || y]", "spoiler[SECRET]"}},
		{"in code after a spoiler", "||SECRET|| `x || y`", "SECRET x || y", []string{"spoiler[SECRET]", "code[x || y]"}},
		{"in code inside a spoiler", "||use `x || y` SECRET||", "use x || y SECRET", []string{"spoiler[use x || y SECRET]", "code[x || y]"}},
		{"tight in two code spans", "`a||b` or `c||d`", "a||b or c||d", []string{"code[a||b]", "code[c||d]"}},
		{"a pair in code", "`||a||` ||b||", "||a|| b", []string{"code[||a||]", "spoiler[b]"}},
		{"in a target", "[a](https://example.com/b||c) ||d||", "a d", []string{"url[a]https://example.com/b||c", "spoiler[d]"}},
		{"loose before a spoiler", "a || b ||SECRET||", "a || b SECRET", []string{"spoiler[SECRET]"}},
		{"loose before a spaced spoiler", "a || b || SECRET ||", "a || b  SECRET ", []string{"spoiler[ SECRET ]"}},
		{"loose after a spaced spoiler", "|| SECRET || and a || b", " SECRET  and a || b", []string{"spoiler[ SECRET ]"}},
		{"loose inside a spoiler", "||a || SECRET||", "a || SECRET", []string{"spoiler[a || SECRET]"}},
		{"tight before a spoiler", "a||b ||SECRET||", "a||b SECRET", []string{"spoiler[SECRET]"}},
		{
			"in code before, loose behind parentheses", "use `a || b` (||SECRET||), then c || d", "use a || b (SECRET), then c || d",
			[]string{"code[a || b]", "spoiler[SECRET]"},
		},
		{
			"in code before, loose behind a comma", "use `a || b` ||SECRET!||, then c || d", "use a || b SECRET!, then c || d",
			[]string{"code[a || b]", "spoiler[SECRET!]"},
		},
		{"in quotes between two loose ones", `a || b "||SECRET||", c || d`, `a || b "SECRET", c || d`, []string{"spoiler[SECRET]"}},
		{"before a comma between two loose ones", "a || b ||SECRET||, c || d", "a || b SECRET, c || d", []string{"spoiler[SECRET]"}},
		{
			"in code before, in quotes", "cmd `x || y`: \"||SECRET||\", c || d", "cmd x || y: \"SECRET\", c || d",
			[]string{"code[x || y]", "spoiler[SECRET]"},
		},
		{"a full stop and a loose one behind", "||SECRET!||. a|| b", "SECRET!. a|| b", []string{"spoiler[SECRET!]"}},
		{"spaced, a full stop and a loose one behind", "t || SECRET ||. a||b", "t  SECRET . a||b", []string{"spoiler[ SECRET ]"}},
		{"an escaped one behind", `|| SECRET ||x\|| y`, " SECRET x|| y", []string{"spoiler[ SECRET ]"}},
		{"in code behind a spaced spoiler", "|| SECRET ||`x|| y`", " SECRET x|| y", []string{"spoiler[ SECRET ]", "code[x|| y]"}},
		{"escaped", `\|| a ||SECRET||`, "|| a SECRET", []string{"spoiler[SECRET]"}},
		{"nothing between", "a |||| b", "a |||| b", nil},
		{"only blanks between", "a || || b", "a || || b", nil},
		{"more bars around", "||||SECRET||||", "||SECRET||", []string{"spoiler[SECRET]"}},
		{"in a word", "a||b||c", "abc", []string{"spoiler[b]"}},
		{"spaced pair", "a || b || c", "a  b  c", []string{"spoiler[ b ]"}},
		{"in a link text", "[a || b || c](https://example.com)", "a || b || c", []string{"url[a || b || c]https://example.com"}},
		{"unclosed in a link text", "[a || b ||c](https://example.com)", "a || b ||c", []string{"url[a || b ||c]https://example.com"}},
	})
}

// Where the markers pair equally well in two ways, a spoiler that would tear a
// line or a pair of other markers apart is not the one that was meant.
func TestParseMarkdown_ALooseBarBeforeASpacedSpoiler(t *testing.T) {
	lines := "a" + strings.Repeat("\nb", 200)

	checkMarkerCases(t, []markerCase{
		{"on the line before", "* a || b\n* || SECRET || c", "* a || b\n*  SECRET  c", []string{"spoiler[ SECRET ]"}},
		{"in bold", "**a || b** || SECRET || c", "a || b  SECRET  c", []string{"bold[a || b]", "spoiler[ SECRET ]"}},
		{"in bold, cyrillic", "**б || в** || SECRET || г", "б || в  SECRET  г", []string{"bold[б || в]", "spoiler[ SECRET ]"}},
		{"in italic", "_a || b_ || SECRET || c", "a || b  SECRET  c", []string{"italic[a || b]", "spoiler[ SECRET ]"}},
		{"between two words", "a||b || SECRET || c", "a||b  SECRET  c", []string{"spoiler[ SECRET ]"}},
		{"behind the spoiler", "a || SECRET || **b || c**", "a  SECRET  b || c", []string{"spoiler[ SECRET ]", "bold[b || c]"}},
		{"a spoiler of many lines", "||" + lines + "||", lines, []string{"spoiler[" + lines + "]"}},
	})
}

func TestParseMarkdown_SpoilersThatPairInOrder(t *testing.T) {
	checkMarkerCases(t, []markerCase{
		{"spaced, between code", "`||` || SECRET || `||`", "||  SECRET  ||", []string{"code[||]", "spoiler[ SECRET ]", "code[||]"}},
		{
			"two spaced, between code", "`||`: || a || and || b || `|| c`", "||:  a  and  b  || c",
			[]string{"code[||]", "spoiler[ a ]", "spoiler[ b ]", "code[|| c]"},
		},
		{"a word right between", "Name || a ||Age|| b ||", "Name  a Age b ", []string{"spoiler[ a ]", "spoiler[ b ]"}},
		{"a word right between, more around", "x || a ||and|| b || y", "x  a and b  y", []string{"spoiler[ a ]", "spoiler[ b ]"}},
		{"punctuation in front", "`||a||` ||...b|| `c`", "||a|| ...b c", []string{"code[||a||]", "spoiler[...b]", "code[c]"}},
		{"behind an address", "<https://a.b/x||y> ||*c*||and||!d||", "https://a.b/x||y cand!d", []string{
			"url[https://a.b/x||y]https://a.b/x||y", "italic[c]", "spoiler[c]", "spoiler[!d]",
		}},
	})
}

// Every "||" in these texts is one half of a spoiler or part of code or an
// address, so each SECRET has to be hidden, and not by a spoiler with code
// over it.
func TestParseMarkdown_SpoilersAmongCodeAreHidden(t *testing.T) {
	whole := []string{
		"word", "и он", "`||`", "`a || b`", "`a||b`", "`||a||`", "`|| a`", "`a ||`", "``a||b``", "`code`", "<https://e.x/a||b>",
		"[l](https://e.x/a||b)", "[l](https://e.x)", "**b**", "a_b", "б_в", "2 * 3", "(", "-",
	}
	halves := []string{
		"it`s", "use `ls`", "`", "``", "or [docs](https://e.x)", "x](https://e.x)", "y)", "c>", "||b||", "|| b ||",
		"word", "и он", "`a || b`", "`a||b`", "[l](https://e.x/a||b)", "**b**", "2 * 3",
	}

	for _, texts := range []struct {
		name            string
		spoilers, after []string
		perText         int
	}{
		{"whole", []string{
			"||SECRET||", "|| SECRET ||", "||...SECRET!||", "||(SECRET)||", "|| a SECRET. ||", "||*SECRET*||", "||б SECRET||",
		}, whole, 3},
		{"with an open mark", []string{
			"||it`s SECRET||", "|| it`s SECRET ||", "||SECRET ` x||", "||SECRET `||", "|| SECRET `` x ||",
			"||see [1 SECRET||", "|| see [1 SECRET ||",
			"||a [b](SECRET||", "|| a [b](SECRET ||", "||SECRET <https://e.x/a||", "||(it``s SECRET)||",
		}, halves, 1},
	} {
		t.Run(texts.name, func(t *testing.T) {
			random := rand.New(rand.NewPCG(1, 2))
			pick := func(from []string) string { return from[random.IntN(len(from))] }
			sep := func() string { return pick([]string{" ", ", ", ". ", "\n", "\n* "}) }

			for range 20_000 {
				text := pick(whole)
				for range 1 + random.IntN(texts.perText) {
					before, spoiler := sep(), pick(texts.spoilers)
					if !strings.HasPrefix(spoiler, "|| ") && random.IntN(2) == 0 {
						before = " は"
					}

					text += before + spoiler
				}

				for range random.IntN(4) {
					text += sep() + pick(texts.after)
				}

				checkSecretsHidden(t, text)
			}
		})
	}
}

func checkSecretsHidden(t *testing.T, text string) {
	t.Helper()

	plain, entities := ParseMarkdown(text)
	described := describeEntities(t, plain, entities)
	hidden := 0

	for _, entity := range described {
		if strings.HasPrefix(entity, "spoiler[") {
			hidden += strings.Count(entity, "SECRET")
		}
	}

	inCode := slices.ContainsFunc(described, func(entity string) bool {
		return strings.HasPrefix(entity, "code[") && strings.Contains(entity, "SECRET")
	})
	if inCode || hidden != strings.Count(text, "SECRET") {
		t.Fatalf("%q shows a hidden text: %q", text, described)
	}
}

// Telegram stores a spoiler split around the code in it, so that everyone reads
// the code.
func TestValidateMarkdown_RefusesCodeInASpoiler(t *testing.T) {
	for source, code := range map[string]string{
		"||probe `c` tail||":        "c",
		"||`c`||":                   "c",
		"||use `x || y` S||":        "x || y",
		"||`c` a||":                 "c",
		"**a ||b `c`|| d**":         "c",
		"||*a `c` b*||":             "c",
		"`x` ||a|| ||b `c`||":       "c",
		"> ||a `c`||":               "c",
		"run || with `x` then || b": "x",
		"||a\n```go\nc\n```\nb||":   "c",
		"||a\n~~~\nc\n~~~\nb||":     "c",
		"||a\n\n    c\n\nb||":       "c",
		"\\|\\| `x` ||a `c`||":      "c",
		"|| S || `x`||`y`":          "x",
		"||a `` ` `` b||":           "`",
	} {
		want := fmt.Sprintf("the code %q cannot stand inside a spoiler, which would not hide it", code)

		err := ValidateMarkdown(source)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("ValidateMarkdown(%q) = %v, want a refusal that names %q", source, err, code)
		}
	}
}

func TestValidateMarkdown_AcceptsCodeOutsideASpoiler(t *testing.T) {
	for _, source := range []string{
		"`a ||b|| c`",
		"```\na ||b|| c\n```",
		"`c`||a||`d`",
		"||a|| `c` ||b||",
		"||a||\n```\nc\n```\n||b||",
		"||a \\`c\\`||",
		"\\|\\| `c` \\|\\|",
		"**a `c`** ||b||",
		"[||a `b`||](https://example.com)",
		"||a||\n\n    c",
	} {
		err := ValidateMarkdown(source)
		if err != nil {
			t.Errorf("ValidateMarkdown(%q) = %v, want nil", source, err)
		}
	}
}
