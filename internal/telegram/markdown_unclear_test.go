package telegram

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"unicode"
)

func TestParseMarkdown_BarsThatPairInOneWayOnly(t *testing.T) {
	checkMarkerCases(t, []markerCase{
		{"a loose one before", "a || b ||c||", "a || b c", []string{"spoiler[c]"}},
		{"a loose one behind", "||a|| b || c", "a b || c", []string{"spoiler[a]"}},
		{"a loose one between", "||a|| b || c ||d||", "a b || c d", []string{"spoiler[a]", "spoiler[d]"}},
		{"three spoilers", "||a||, ||b|| (||c||)", "a, b (c)", []string{"spoiler[a]", "spoiler[b]", "spoiler[c]"}},
		{"punctuation on both sides of a bar", `||a!||. (||"b"||)`, `a!. ("b")`, []string{"spoiler[a!]", `spoiler["b"]`}},
		{"next to style markers", "**||a||** _||b||_", "a b", []string{"spoiler[a]", "bold[a]", "spoiler[b]", "italic[b]"}},
		{"punctuation in front, a loose one in a word", "a||b ||...c||", "a||b ...c", []string{"spoiler[...c]"}},
		{"punctuation in front, a spaced loose one", "a || b ||...c||", "a || b ...c", []string{"spoiler[...c]"}},
		{"a bracket and a loose one in front", "a || b (||...c||)", "a || b (...c)", []string{"spoiler[...c]"}},
		{"in quotes, a loose one behind", `"||...c||" a || b`, `"...c" a || b`, []string{"spoiler[...c]"}},
		{"in quotes, a loose one right behind", `"||...a!||" || b`, `"...a!" || b`, []string{"spoiler[...a!]"}},
		{"in bold, a loose one in front", "a || b **||...c||**", "a || b ...c", []string{"spoiler[...c]", "bold[...c]"}},
		{"over a line break", "||a\nb|| ||c||", "a\nb c", []string{"spoiler[a\nb]", "spoiler[c]"}},
		{"in a link text", "[||a|| b ||c||](https://example.com)", "a b c", []string{
			"spoiler[a]", "url[a b c]https://example.com", "spoiler[c]",
		}},
		{"others in code", "`x||y` ||a|| `||` ||b||", "x||y a || b", []string{"code[x||y]", "spoiler[a]", "code[||]", "spoiler[b]"}},
		{"a word in front, another in a link text", "foo||**a**||. Use [||](https://example.com)", "fooa. Use ||", []string{
			"bold[a]", "spoiler[a]", "url[||]https://example.com",
		}},
		{"a word in front, another in code", "foo||**a**||. Use `||`", "fooa. Use ||", []string{"bold[a]", "spoiler[a]", "code[||]"}},
		{"a quote opens the hidden text", `||"a"|| b|| c`, `"a" b|| c`, []string{`spoiler["a"]`}},
		{"a dash and a quote open the hidden text", `a ||b, - ||"c"|| d`, `a ||b, - "c" d`, []string{`spoiler["c"]`}},
		{"others escaped", `a \|\| b ||c|| d \|\| e`, "a || b c d || e", []string{"spoiler[c]"}},
	})
}

// These scripts put no blank between two words, so a letter right outside of a
// spoiler does not tell that a bar stands in a word.
//
//nolint:gosmopolitan // these scripts are what is tested
func TestParseMarkdown_SpoilersInScriptsWithoutBlanks(t *testing.T) {
	for name, text := range map[string]string{
		"Han":            "是%s和%s。",
		"Hiragana":       "は%sと%sです",
		"Katakana":       "パス%sメモ%sデス",
		"prolonged":      "サーバー%sユーザー%s",
		"half-width":     "ｻｰﾊﾞｰ%sﾕｰｻﾞｰ%s",
		"Thai":           "รหัส%sและ%sครับ",
		"Lao":            "ລະຫັດ%sແລະ%sແດ່",
		"Khmer":          "លេខ%sនិង%sបាន",
		"Myanmar":        "စကား%sနှင့်%sပါ",
		"a loose one":    "是%s和%s。 a || b",
		"three spoilers": "是%[1]s和%[2]s或%[1]s。",
	} {
		t.Run(name, func(t *testing.T) {
			source := fmt.Sprintf(text, "||SECRET||", "||SECRET!||")

			err := ValidateMarkdown(source)
			if err != nil {
				t.Fatalf("ValidateMarkdown(%q) = %v, want nil", source, err)
			}

			checkSecretsHidden(t, source)
		})
	}
}

func isUnclear(text string) bool {
	_, entities := parseMarkdown(text)

	return slices.ContainsFunc(entities, func(ent rawEntity) bool {
		return ent.kind == kindUnclearBars
	})
}

//nolint:gosmopolitan // these scripts are what is tested
func unclearSources() []string {
	return []string{
		"a || b ||SECRET|| c || d",
		"x || a ||SECRET|| b || y",
		"a || b || SECRET || c",
		"|| SECRET || and || SECRET ||",
		"**a ||b** || SECRET || c",
		"p||q||SECRET||r||s",
		"p||q ||SECRET|| r||s",
		"пароль||SECRET||и||SECRET||x",
		"비밀||SECRET||와||SECRET||다",
		"||,||(SECRET||",
		"||||SECRET||||",
		"|| || ||",
		"[a || b || c || d](https://example.com)",
		"||a|| [b || c || d || e](https://example.com)",
		"> a || b || c || d",
		"**a || b || c** || d",
		"а||b`c||д||e`f||",
		"a || b || SECRET ||",
		"|| SECRET || and a || b",
		"||a || SECRET||",
		`a || b "||SECRET||", c || d`,
		"a || b ||SECRET||, c || d",
		"||SECRET!||. a|| b",
		"t || SECRET ||. a||b",
		"* a || b\n* || SECRET || c",
		"**a || b** || SECRET || c",
		"**б || в** || SECRET || г",
		"_a || b_ || SECRET || c",
		"a||b || SECRET || c",
		"a || SECRET || **b || c**",
		"`||`: || a || and || b || `|| c`",
		"Name || a ||Age|| b ||",
		"x || a ||and|| b || y",
		"<https://a.b/x||y> ||*c*||and||!d||",
		"||use `x||y` b||c",
		"* a || b\n* || SECRET ||",
		"x__a || b__y || SECRET ||",
		"имя_a || b_поля || SECRET ||",
		"**x__a || b__y || SECRET ||**",
		"|| S || `x`||`y`",
		"||SECRET ||, b||",
		"see ||SECRET ||. And a|| b",
		"||a|| b ||SECRET ||.c||",
		"密码||SECRET ||, b||",
		"|| SECRET 🙂||. And a|| b",
		"|| SECRET 100 %||, or a|| b",
		"|| SECRET -||, a|| b",
		"|| SECRET ||, a|| b",
		"a ||, (b)|| SECRET||",
		"Password||**SECRET**||. Use **||** on both sides to hide text.",
		"foo||(SECRET)||; the **||** operator",
		"Hide text with bars (||) on both sides.\n\nPassword:||**SECRET**||is new.",
		"Never type ||!\n\nThe code (||«SECRET»||for now) changes daily.",
		"foo||(SECRET)||- and **||**",
		"foo||(SECRET)||\" and **||**",
		"foo||(SECRET)||🙂 and **||**",
		"||- x\n\nfoo||(SECRET)||s",
		"\"||\" x\n\nfoo||(SECRET)||s",
		"||🙂 x\n\nfoo||(SECRET)||s",
		"foo||**SECRET**||. Then ||**b**||",
		"foo||**SECRET**||. Then **||b||**",
	}
}

func TestValidateMarkdown_RefusesBarsThatPairInMoreWaysOrNone(t *testing.T) {
	const cure = ` with no blank inside the bars and no word right outside, every other || as \|\|, or use parseMode html or markdownv2`

	for _, source := range unclearSources() {
		err := ValidateMarkdown(source)
		if err == nil || !strings.Contains(err.Error(), cure) {
			t.Errorf("ValidateMarkdown(%q) = %v, want a refusal that names the cure", source, err)
		}
	}
}

func TestValidateMarkdown_ShowsACodeBlockBetweenUnclearBars(t *testing.T) {
	err := ValidateMarkdown("a || b\n```\ncode\n```\n|| c || d")
	if want := "|| b\\n```…```\\n|| c ||"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("ValidateMarkdown() = %v, want %s in it", err, want)
	}
}

// Nothing of a text with fewer than three bars is refused for them.
func TestValidateMarkdown_AcceptsUpToTwoBars(t *testing.T) {
	for _, source := range []string{
		"a || b", "a || b || c", "|| a || b", "a||b||c", "||||", "|| ||", "[a || b || c](https://example.com)", "`a || b` || c || `d||e`",
	} {
		err := ValidateMarkdown(source)
		if err != nil {
			t.Errorf("ValidateMarkdown(%q) = %v, want nil", source, err)
		}
	}
}

// In texts made of these pieces, a spoiler with no blank inside its bars and no
// letter outside is hidden or refused.
//
//nolint:gosmopolitan // these scripts are what is tested
func TestParseMarkdown_ASpoilerAmongLooseBarsIsHiddenOrRefused(t *testing.T) {
	random := rand.New(rand.NewPCG(5, 40))
	pick := func(from ...string) string { return from[random.IntN(len(from))] }

	accepted := 0

	for range 50_000 {
		text := ""
		for range random.IntN(4) {
			text += pick("a || b", "a||b", "(a||b)", "||c||", "|| c ||", "d", "日本||語||", "**e || f**", "x_y||z") + pick(" ", ", ", "\n", ": ")
		}

		text += pick("||SECRET||", "||(SECRET)||", "||SECRET!||", "(||a SECRET||)", "**||SECRET||**", `"||SECRET||"`)

		for range random.IntN(4) {
			text += pick(" ", ", ", "\n", ". ") + pick("a || b", "a||b", "(a||b)", "||c||", "|| c ||", "d", "||日||本", "**e || f**")
		}

		if ValidateMarkdown(text) != nil {
			continue
		}

		accepted++

		checkSecretsHidden(t, text)
	}

	if accepted < 5_000 {
		t.Errorf("only %d texts are accepted, too few to tell anything", accepted)
	}
}

//nolint:gosmopolitan // these scripts are what is tested
func TestLooksLikeMarkdown_BarsThatDoNotPairForCertain(t *testing.T) {
	for text, want := range map[string]bool{
		"p||q ||secret|| r||s":           true,
		"a || b ||secret|| c || d":       true,
		"**a** ||b c || d || e||":        true,
		"_||a|| b || c || d_":            true,
		"|| a || and || b ||**c**":       true,
		"|| a || and || b ||[c](u.x)":    true,
		"||是||a.||":                      true,
		"make || true || exit 1 || :":    false,
		"||||\n|---|---|\n|| a ||\n":     false,
		"if (a||b||c||d) return":         false,
		"| a || b || c || d |":           false,
		"a || b || c || d":               false,
		"x ||\n  y ||\n  z ||\n  true":   false,
		"是||a||和||b||。":                  true,
		"||| x |\n|---|---|---|\n||||\n": true,
	} {
		if got := LooksLikeMarkdown(text); got != want {
			t.Errorf("LooksLikeMarkdown(%q) = %v, want %v", text, got, want)
		}
	}
}

//nolint:gosmopolitan // these scripts are what is tested
func TestSpacelessScripts_AreLetters(t *testing.T) {
	for _, char := range "是ひカーｰไລខမ々" {
		if !inWord(char) || !unicode.IsLetter(char) || !inSpacelessScript(char) {
			t.Errorf("%q is not a letter of a script without blanks", char)
		}
	}

	for _, char := range "aя한é1" {
		if inSpacelessScript(char) {
			t.Errorf("%q is taken for a letter of a script without blanks", char)
		}
	}
}
