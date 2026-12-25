package telegram

import (
	"slices"
	"strings"
	"testing"
)

type markerCase struct {
	name, input, plain string
	want               []string
}

func checkMarkerCases(t *testing.T, cases []markerCase) {
	t.Helper()

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			plain, entities := ParseMarkdown(test.input)
			if plain != test.plain {
				t.Errorf("plain = %q, want %q", plain, test.plain)
			}

			if got := describeEntities(t, plain, entities); !slices.Equal(got, test.want) {
				t.Errorf("entities = %q, want %q", got, test.want)
			}
		})
	}
}

func TestParseMarkdown_UnderscoresInsideAWordStayAsWritten(t *testing.T) {
	for _, input := range []string{
		"user__profile__name", "имя_поля_тут", "имя__поля__тут", "か_な_", "1_000_000", "x²_a_",
		"__a__b", "__a___b", "a__b_", "a__b_ c", "_a__b", "и\u0306_a_", "का__a__", "____a_",
	} {
		plain, entities := ParseMarkdown(input)
		if plain != input || len(entities) != 0 {
			t.Errorf("ParseMarkdown(%q) = %q with %q, want the text alone", input, plain, describeEntities(t, plain, entities))
		}
	}
}

func TestParseMarkdown_UnderscoresAroundAWordStillFormat(t *testing.T) {
	checkMarkerCases(t, []markerCase{
		{"beside punctuation", "(_a_), __b__.", "(a), b.", []string{"italic[a]", "underline[b]"}},
		{"identifier inside", "__my_var x__", "my_var x", []string{"underline[my_var x]"}},
		{"identifier in bold", "**user__profile__name**", "user__profile__name", []string{"bold[user__profile__name]"}},
		{"cyrillic identifier in bold", "**имя_поля_тут**", "имя_поля_тут", []string{"bold[имя_поля_тут]"}},
		{"identifier in a strike", "~~a__b__c~~", "a__b__c", []string{"strike[a__b__c]"}},
		{"cyrillic", "вот _это_ и __то__", "вот это и то", []string{"italic[это]", "underline[то]"}},
		{"inside another pair", "**_a_** ж**__b__**ж", "a жbж", []string{"italic[a]", "bold[a]", "underline[b]", "bold[b]"}},
		{"after an emoji", "\u2705\ufe0f_a_", "\u2705\ufe0fa", []string{"italic[a]"}},
		{"before an emoji", "__a__\u2705", "a\u2705", []string{"underline[a]"}},
		{"after a keycap", "1\ufe0f\u20e3_a_", "1\ufe0f\u20e3a", []string{"italic[a]"}},
		{"spare underscore after", "__a___", "a_", []string{"underline[a]"}},
		{"between code spans", "`a`__`a`_", "a__a_", []string{"code[a]", "code[a]"}},
	})
}

// Two spoiler markers anywhere outside a code block bring back the reading
// in which identifiers may lose their underscores, because the one
// that keeps them can leave the text of a spoiler readable.
func TestParseMarkdown_ATextThatMayHoldASpoilerKeepsItHidden(t *testing.T) {
	for _, input := range []string{
		"x__a || b__y || SECRET ||",
		"имя_a || b_поля || SECRET ||",
		"**x__a || b__y || SECRET ||**",
	} {
		plain, entities := ParseMarkdown(input)

		hidden := slices.ContainsFunc(describeEntities(t, plain, entities), func(entity string) bool {
			return strings.HasPrefix(entity, "spoiler[") && strings.Contains(entity, "SECRET")
		})
		if !hidden {
			t.Errorf("ParseMarkdown(%q) = %q with %q, want SECRET in a spoiler", input, plain, describeEntities(t, plain, entities))
		}
	}
}

func TestParseMarkdown_WhichBarsCountAsSpoilerMarkers(t *testing.T) {
	checkMarkerCases(t, []markerCase{
		{"one pair of bars", "a || b x__y__z", "a || b x__y__z", nil},
		{"in a code span, no bullets", "a `x || y || z` b", "a x || y || z b", []string{"code[x || y || z]"}},
	})
}
