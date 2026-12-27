package telegram

import (
	"slices"
	"testing"

	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

// Telegram trims the end of a text and drops an entity that reaches into what it
// trimmed, so no entity may.
func TestParseText_NoEntityReachesTheTrimmedEnd(t *testing.T) {
	checkMarkup(t, ParseModeMarkdownV2, map[string]markupCase{
		"block with a language":     {"```go\nx := 1\n```", "x := 1", []string{"pre[x := 1]go"}},
		"block behind text":         {"a\n```go\nx := 1\n```", "a\nx := 1", []string{"pre[x := 1]go"}},
		"block before text":         {"```go\nx := 1\n```\ntail", "x := 1\n\ntail", []string{"pre[x := 1\n]go"}},
		"block without a break":     {"```go\nx := 1```", "x := 1", []string{"pre[x := 1]go"}},
		"style":                     {"a *b *", "a b", []string{"bold[b]"}},
		"ends at the trimmed end":   {"a *b* \n ", "a b", []string{"bold[b]"}},
		"inside the trimmed end":    {"*a*_ _ __\n__", "a", []string{"bold[a]"}},
		"only the outer one":        {"*a _b_ *", "a b", []string{"bold[a b]", "italic[b]"}},
		"only the outer, two units": {"*a _" + robot + "_ \n*", "a " + robot, []string{"bold[a " + robot + "]", "italic[" + robot + "]"}},
		"quote":                     {">a\n>b\n", "a\nb", []string{"quote[a\nb]"}},
		"start of the text":         {" *b* x", " b x", []string{"bold[b]"}},
		"start of an entity":        {"* b* x", " b x", []string{"bold[ b]"}},
	})

	checkMarkup(t, ParseModeHTML, map[string]markupCase{
		"block":                {"<pre>x = 1\n</pre>", "x = 1", []string{"pre[x = 1]"}},
		"style":                {"a <b>b </b>", "a b", []string{"bold[b]"}},
		"control characters":   {"<b>b\t\r\n&#1;&#31;</b>", "b", []string{"bold[b]"}},
		"removed characters":   {"<b>b &#x2028;&#x202e;</b>", "b", []string{"bold[b]"}},
		"no-break space stays": {"<b>b&#160;</b> ", "b\u00a0", []string{"bold[b\u00a0]"}},
		"only blanks":          {" <b> \n</b>", "", nil},
		"nothing":              {"<b></b>", "", nil},
	})

	checkMarkup(t, ParseModeCommonMark, map[string]markupCase{
		"style":       {"a **b **", "a b", []string{"bold[b]"}},
		"code":        {"a `c `", "a c", []string{"code[c]"}},
		"two units":   {"**" + robot + " **", robot, []string{"bold[" + robot + "]"}},
		"no markup":   {"a \n", "a", nil},
		"only blanks": {" \n", "", nil},
	})
}

func TestParseModes_NoRequestHasAnEntityOverTheTrimmedEnd(t *testing.T) {
	t.Parallel()

	sources := map[string]string{
		ParseModeMarkdownV2: "a *b *\n",
		ParseModeHTML:       "a <b>b </b>\n",
		ParseModeCommonMark: "a **b **\n",
	}

	check := func(name, mode, text string, entities []tg.MessageEntityClass) {
		t.Helper()

		if text != "a b" || !slices.Equal(ConvertEntities(entities), []Entity{{Type: EntityTypeBold, Offset: 2, Length: 1}}) {
			t.Errorf("%s in %s: sent %q with %v, want \"a b\" with b in bold", name, mode, text, entities)
		}
	}

	for mode, source := range sources {
		for name, write := range textWrites(t) {
			inv := &textInvoker{}

			err := write(newTextWrapper(inv), source, mode)
			if err != nil {
				t.Fatalf("%s in %s: %v", name, mode, err)
			}

			check(name, mode, inv.text, inv.entities)
		}

		for name, texts := range checklistWrites(t, source, mode) {
			for _, text := range texts {
				check(name, mode, text.Text, text.Entities)
			}
		}
	}
}

// checklistWrites returns the texts each method that writes a checklist sends
// for source.
func checklistWrites(t *testing.T, source, mode string) map[string][]tg.TextWithEntities {
	t.Helper()

	created, added, edited := groceriesInvoker(), groceriesInvoker(), groceriesInvoker()

	_, err := newWrapperWithInvoker(created).SendChecklist(t.Context(), scopePeer,
		&NewChecklist{Title: source, Tasks: []string{source}}, SendOpts{ParseMode: mode})
	if err != nil {
		t.Fatalf("SendChecklist: %v", err)
	}

	_, err = newWrapperWithInvoker(added).AddChecklistTasks(t.Context(), scopePeer, 3, []string{source}, mode)
	if err != nil {
		t.Fatalf("AddChecklistTasks: %v", err)
	}

	_, err = newWrapperWithInvoker(edited).EditChecklist(t.Context(), scopePeer, 3, &ChecklistEdit{
		Title: &source, Tasks: []ChecklistTaskText{{ID: 1, Text: source}}, ParseMode: mode,
	})
	if err != nil {
		t.Fatalf("EditChecklist: %v", err)
	}

	sent := created.sent.Media.(*tg.InputMediaTodo).Todo
	changed := edited.edited.Media.(*tg.InputMediaTodo).Todo

	return map[string][]tg.TextWithEntities{
		"create":     {sent.Title, sent.List[0].Title},
		"add tasks":  {added.appended.List[0].Title},
		"edit tasks": {changed.Title, changed.List[taskIndex(changed.List, 1)].Title},
	}
}

func TestEditMessage_NotModifiedCountsTheShortenedEntities(t *testing.T) {
	t.Parallel()

	wrap := NewWrapper(tg.NewClient(refusingInvoker{err: tgerr.New(400, "MESSAGE_NOT_MODIFIED")}))

	msg, err := wrap.EditMessage(t.Context(), InputPeer{Type: PeerUser, ID: 1, AccessHash: 2}, 42,
		"<b>a </b><i> </i>", ParseModeHTML, true)
	if err != nil {
		t.Fatalf("EditMessage: %v", err)
	}

	if want := []Entity{{Type: EntityTypeBold, Length: 1}}; !slices.Equal(msg.Entities, want) {
		t.Errorf("entities = %+v, want %+v", msg.Entities, want)
	}
}

// Blanks alone are an empty text: a message is refused, a file goes out without
// a caption.
func TestParseModes_BlankTextIsAnEmptyText(t *testing.T) {
	t.Parallel()

	const empty = "message text cannot be empty"

	refusals := map[string]string{"send": empty, "edit": empty, "draft": ErrEmptyDraft.Error()}

	for name, write := range textWrites(t) {
		for mode, source := range map[string]string{
			ParseModeCommonMark: " \n", ParseModeMarkdownV2: "* *\n", ParseModeHTML: "<b> </b>\n",
		} {
			const untouched = "nothing was sent"

			inv := &textInvoker{text: untouched}
			want := refusals[name]

			err := write(newTextWrapper(inv), source, mode)

			switch {
			case want != "" && (err == nil || err.Error() != want || inv.text != untouched):
				t.Errorf("%s in %s: err = %v, sent %q; want %q and no request", name, mode, err, inv.text, want)
			case want == "" && (err != nil || inv.text != "" || len(inv.entities) != 0):
				t.Errorf("%s in %s: err = %v, sent %q with %v; want no caption", name, mode, err, inv.text, inv.entities)
			}
		}
	}
}
