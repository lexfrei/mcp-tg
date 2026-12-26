package telegram

import (
	"strings"
	"testing"
	"time"
)

// hostileMessages hold what makes the parser read on from many places, or as
// many entities as are rendered, at Telegram's own limit on a message.
func hostileMessages() map[string]Message {
	const length = 4096

	every := func(step, size int, kind, unit string) Message {
		url := ""
		if kind == EntityTypeTextURL {
			url = "u"
		}

		msg := Message{Text: strings.Repeat(unit, length/len(unit))}
		for start := 0; len(msg.Entities) < maxRenderedEntities; start += step {
			msg.Entities = append(msg.Entities, Entity{Type: kind, Offset: start, Length: size, URL: url})
		}

		return msg
	}

	target := func(unit string) Message {
		return Message{Text: "a", Entities: []Entity{{
			Type: EntityTypeTextURL, Length: 1, URL: strings.Repeat(unit, (MaxMarkdownSource-8)/len(unit)),
		}}}
	}

	nested := Message{Text: strings.Repeat("a", length)}
	for idx := range maxRenderedDepth {
		kinds := []string{EntityTypeItalic, EntityTypeSpoiler}
		nested.Entities = append(nested.Entities, Entity{Type: kinds[idx%len(kinds)], Offset: idx, Length: length - 2*idx})
	}

	return map[string]Message{
		"brackets":           {Text: strings.Repeat("[", length)},
		"indented lines":     {Text: strings.Repeat("\n    a", length/6)},
		"italic letters":     every(2, 1, EntityTypeItalic, "a"),
		"italic list items":  every(2, 1, EntityTypeItalic, "- "),
		"code of backticks":  every(4, 3, EntityTypeCode, "`a` "),
		"links":              every(2, 1, EntityTypeTextURL, "["),
		"blocks":             every(2, 1, EntityTypePre, "a"),
		"quotes":             every(4, 1, EntityTypeBlockquote, "a\n\n\n"),
		"nested":             nested,
		"parentheses":        target("("),
		"closed parentheses": target(")"),
		"quotes in a target": target(` "`),
		"brackets in target": target("]("),
		"code of brackets":   {Text: strings.Repeat("[(", length/2), Entities: []Entity{{Type: EntityTypeCode, Length: length}}},
	}
}

func TestRenderMarkdown_HostileMessages(t *testing.T) {
	const budget = time.Second

	for name, msg := range hostileMessages() {
		t.Run(name, func(t *testing.T) {
			started := cpuTime(t)
			_, rendered := RenderMarkdown(msg.Text, msg.Entities)
			elapsed := cpuTime(t) - started

			t.Logf("took %v, rendered: %v", elapsed, rendered)

			if elapsed > budget {
				t.Errorf("took %v, budget %v", elapsed, budget)
			}
		})
	}
}

func TestRenderMarkdown_LimitsDepth(t *testing.T) {
	nested := func(depth int) []Entity {
		entities := make([]Entity, depth)
		for idx := range entities {
			entities[idx] = Entity{Type: EntityTypeBold, Offset: idx, Length: 2*depth - 2*idx}
		}

		return entities
	}

	// The round-trip check would refuse either one, so it is left out.
	for depth, want := range map[int]bool{maxRenderedDepth: true, maxRenderedDepth + 1: false} {
		if _, ok := renderMarkdown(strings.Repeat("a", 2*depth), nested(depth)); ok != want {
			t.Errorf("%d entities inside each other: written = %v, want %v", depth, ok, want)
		}
	}
}
