package telegram

import (
	"slices"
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

func TestParseMarkdown_UnderscoresInsideWordsAreLiteral(t *testing.T) {
	for _, input := range []string{
		"user__profile__name", "x__a__y", "имя_поля_тут", "имя__поля__тут", "__a__b", "a__b_", "a_b_",
		"и\u0306_a_", "か_な_", "1_000_000", "_a__b", "x² _a_² y",
	} {
		plain, entities := ParseMarkdown(input)
		if plain != input || len(entities) != 0 {
			t.Errorf("ParseMarkdown(%q) = %q with %v, want the text alone", input, plain, entities)
		}
	}

	checkMarkerCases(t, []markerCase{
		{"beside punctuation", "(_a_), __b__.", "(a), b.", []string{"italic[a]", "underline[b]"}},
		{"after an emoji", "\u2705\ufe0f_a_", "\u2705\ufe0fa", []string{"italic[a]"}},
		{"after a keycap", "1\ufe0f\u20e3_a_", "1\ufe0f\u20e3a", []string{"italic[a]"}},
		{"rest of a closing run", "_a__.b_", "a_.b_", []string{"italic[a]"}},
	})
}
