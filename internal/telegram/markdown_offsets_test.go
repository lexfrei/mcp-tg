package telegram

import (
	"slices"
	"testing"
)

func TestParseMarkdown_EntityAroundAFencedBlockCoversAllOfIt(t *testing.T) {
	cases := []struct {
		name, input, plain string
		want               []string
	}{
		{"quote", "> ```\ncode\n```", "code", []string{"quote[code]", "pre[code]"}},
		{"bold with text around", "**x ```\ncode\n``` y**", "x code y", []string{"bold[x code y]", "pre[code]"}},
		{
			"two blocks and a later entity", "**```\nab" + robot + "\n``` ```\ncd\n```** *z*", "ab" + robot + " cd z",
			[]string{"bold[ab" + robot + " cd]", "pre[ab" + robot + "]", "pre[cd]", "italic[z]"},
		},
		{"entity before the block", "**a** ```\ncode\n```", "a code", []string{"bold[a]", "pre[code]"}},
		{"entity that ends where the block begins", "**a**```\ncode\n```", "acode", []string{"bold[a]", "pre[code]"}},
		{"one-character block", "**x ```\nc\n```**", "x c", []string{"bold[x c]", "pre[c]"}},
	}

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
