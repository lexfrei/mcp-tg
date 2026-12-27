package tools

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/tgerr"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
)

func userPeer() telegram.InputPeer {
	return telegram.InputPeer{Type: telegram.PeerUser, ID: 5, AccessHash: 1}
}

func boldChecklist() telegram.Checklist {
	bold := telegram.Entity{Type: telegram.EntityTypeBold, Length: 1}

	return telegram.Checklist{
		Title: "Trip", TitleEntities: []telegram.Entity{bold},
		Tasks: []telegram.ChecklistTask{
			{ID: 1, Text: "Pack", Entities: []telegram.Entity{bold, {Type: telegram.EntityTypeURL, Length: 2}}},
			{ID: 2, Text: "Go", Entities: []telegram.Entity{bold}},
		},
	}
}

func TestChecklistsCreate(t *testing.T) {
	list := boldChecklist()
	mock := &mockClient{peer: channelPeer(), group: &telegram.GroupInfo{IsForum: true}, message: &telegram.Message{ID: 8, Checklist: &list}}

	_, result, err := NewChecklistsCreateHandler(mock)(context.Background(), nil, ChecklistsCreateParams{
		Peer: "@team", Title: "**T**rip", Tasks: []string{"Pack", "Go"}, OthersCanAppend: new(true), OthersCanComplete: new(true),
		ParseMode: "CommonMark", TopicID: new(4), ReplyTo: new(5), ReplyToTask: new(3), Silent: new(true), ScheduleDate: new(1900000000),
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	wantList := &telegram.NewChecklist{
		Title: "**T**rip", Tasks: []string{"Pack", "Go"}, OthersCanAppend: true, OthersCanComplete: true,
	}
	if !reflect.DeepEqual(mock.lastNewChecklist, wantList) {
		t.Errorf("list = %+v, want %+v", mock.lastNewChecklist, wantList)
	}

	wantOpts := telegram.SendOpts{
		TopicID: 4, ReplyTo: 5, ReplyToTask: 3, Silent: true, ScheduleDate: 1900000000, ParseMode: telegram.ParseModeCommonMark,
	}
	if !reflect.DeepEqual(mock.lastSendOpts, wantOpts) {
		t.Errorf("opts = %+v, want %+v", mock.lastSendOpts, wantOpts)
	}

	if result.MessageID != 8 || result.EntitiesParsed != 3 || result.Checklist != &list ||
		result.Output != "Checklist sent as message 8\nchecklist: Trip\ntask 1 [ ]: Pack\ntask 2 [ ]: Go" {
		t.Errorf("result = %+v", result)
	}
}

func TestChecklistsCreate_NeedsPremium(t *testing.T) {
	mock := &mockClient{
		resolvePeerFn: func(string) (telegram.InputPeer, error) { return userPeer(), nil },
		err:           tgerr.New(403, "PREMIUM_ACCOUNT_REQUIRED"),
	}

	_, _, err := NewChecklistsCreateHandler(mock)(context.Background(), nil, ChecklistsCreateParams{
		Peer: "@ann", Title: "t", Tasks: []string{"a"}, ParseMode: telegram.ParseModePlain,
	})
	if err == nil || !strings.Contains(err.Error(), "Telegram Premium") {
		t.Errorf("err = %v, want Telegram Premium named", err)
	}
}

func TestChecklistsMark(t *testing.T) {
	mock := &mockClient{peer: userPeer()}

	_, result, err := NewChecklistsMarkHandler(mock)(context.Background(), nil, ChecklistsMarkParams{
		Peer: "@ann", MessageID: 3, Completed: []int{1, 2}, Uncompleted: []int{4},
	})
	if err != nil || result.Output != "Checklist in message 3: completed [1 2], not completed [4]" {
		t.Errorf("result = %+v, err = %v", result, err)
	}

	if want := [2][]int{{1, 2}, {4}}; !reflect.DeepEqual(mock.lastMarks, want) {
		t.Errorf("marks = %v, want %v", mock.lastMarks, want)
	}

	for want, params := range map[error]ChecklistsMarkParams{
		ErrPeerRequired:          {MessageID: 3, Completed: []int{1}},
		ErrMessageIDRequired:     {Peer: "@ann", Completed: []int{1}},
		ErrChecklistNothingToSet: {Peer: "@ann", MessageID: 3},
		ErrChecklistMarkedTwice:  {Peer: "@ann", MessageID: 3, Completed: []int{1}, Uncompleted: []int{2, 1}},
	} {
		_, _, err := NewChecklistsMarkHandler(mock)(context.Background(), nil, params)
		if !errors.Is(err, want) || !errors.Is(err, ErrValidation) {
			t.Errorf("params %+v: err = %v, want %v as a validation error", params, err, want)
		}
	}
}

func TestChecklistsAddTasks(t *testing.T) {
	mock := &mockClient{peer: userPeer(), checklist: telegram.Checklist{Tasks: []telegram.ChecklistTask{
		{ID: 10, Text: "Tea", Entities: []telegram.Entity{{Type: telegram.EntityTypeBold, Length: 3}}}, {ID: 11, Text: "Jam"},
	}}}

	_, result, err := NewChecklistsAddTasksHandler(mock)(context.Background(), nil, ChecklistsAddTasksParams{
		Peer: "@ann", MessageID: 3, Tasks: []string{"**Tea**", "Jam"}, ParseMode: telegram.ParseModeCommonMark,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !reflect.DeepEqual(mock.lastAddedTasks, []string{"**Tea**", "Jam"}) || mock.lastParseMode != telegram.ParseModeCommonMark {
		t.Errorf("tasks = %v in %q", mock.lastAddedTasks, mock.lastParseMode)
	}

	if result.EntitiesParsed != 1 || len(result.Tasks) != 2 || result.MessageID != 3 ||
		result.Output != `Tasks added to the checklist in message 3: #10 "Tea", #11 "Jam"` {
		t.Errorf("result = %+v", result)
	}
}

func TestChecklistsEdit(t *testing.T) {
	mock := &mockClient{peer: userPeer(), checklist: boldChecklist()}

	_, result, err := NewChecklistsEditHandler(mock)(context.Background(), nil, ChecklistsEditParams{
		Peer: "@ann", MessageID: 3, Tasks: []ChecklistTaskEdit{{ID: 2, Text: "**G**o"}}, RemoveTasks: []int{7},
		OthersCanAppend: new(false), ParseMode: telegram.ParseModeCommonMark,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	want := &telegram.ChecklistEdit{
		Tasks: []telegram.ChecklistTaskText{{ID: 2, Text: "**G**o"}}, RemoveTasks: []int{7},
		OthersCanAppend: new(false), ParseMode: telegram.ParseModeCommonMark,
	}
	if !reflect.DeepEqual(mock.lastChecklistEdit, want) {
		t.Errorf("edit = %+v, want %+v", mock.lastChecklistEdit, want)
	}

	// Only the texts this call set are counted, or the formatting already there
	// would hide that the new text parsed into none.
	if result.EntitiesParsed != 1 || result.Checklist == nil || result.MessageID != 3 ||
		!strings.HasPrefix(result.Output, "Message 3 has the requested checklist\nchecklist: Trip\n") {
		t.Errorf("result = %+v", result)
	}

	_, _, err = NewChecklistsEditHandler(mock)(context.Background(), nil,
		ChecklistsEditParams{Peer: "@ann", MessageID: 3, ParseMode: telegram.ParseModePlain})
	if !errors.Is(err, ErrChecklistNothingToSet) {
		t.Errorf("err = %v, want ErrChecklistNothingToSet", err)
	}

	for name, params := range map[string]ChecklistsEditParams{
		"two texts":            {Tasks: []ChecklistTaskEdit{{ID: 1, Text: "a"}, {ID: 1, Text: "b"}}},
		"reworded and removed": {Tasks: []ChecklistTaskEdit{{ID: 1, Text: "a"}}, RemoveTasks: []int{1}},
	} {
		params.Peer, params.MessageID, params.ParseMode = "@ann", 3, telegram.ParseModePlain

		_, _, err = NewChecklistsEditHandler(mock)(context.Background(), nil, params)
		if !errors.Is(err, ErrChecklistTaskTwice) || !errors.Is(err, ErrValidation) {
			t.Errorf("%s: err = %v, want ErrChecklistTaskTwice as a validation error", name, err)
		}
	}
}

// Every text of a checklist goes through the checks the other text tools make.
func TestChecklistTexts_AreChecked(t *testing.T) {
	type call func(mode, text string, allowRaw *bool) error

	calls := map[string]call{
		"create title": func(mode, text string, allowRaw *bool) error {
			_, _, err := NewChecklistsCreateHandler(&mockClient{message: &telegram.Message{}})(context.Background(), nil,
				ChecklistsCreateParams{Peer: "@ann", Title: text, Tasks: []string{"a"}, ParseMode: mode, AllowRawMarkdown: allowRaw})

			return err
		},
		"create task": func(mode, text string, allowRaw *bool) error {
			_, _, err := NewChecklistsCreateHandler(&mockClient{message: &telegram.Message{}})(context.Background(), nil,
				ChecklistsCreateParams{Peer: "@ann", Title: "t", Tasks: []string{"a", text}, ParseMode: mode, AllowRawMarkdown: allowRaw})

			return err
		},
		"added task": func(mode, text string, allowRaw *bool) error {
			_, _, err := NewChecklistsAddTasksHandler(&mockClient{})(context.Background(), nil,
				ChecklistsAddTasksParams{Peer: "@ann", MessageID: 3, Tasks: []string{"a", text}, ParseMode: mode, AllowRawMarkdown: allowRaw})

			return err
		},
		"edited title": func(mode, text string, allowRaw *bool) error {
			_, _, err := NewChecklistsEditHandler(&mockClient{})(context.Background(), nil,
				ChecklistsEditParams{Peer: "@ann", MessageID: 3, Title: &text, ParseMode: mode, AllowRawMarkdown: allowRaw})

			return err
		},
		"edited task": func(mode, text string, allowRaw *bool) error {
			_, _, err := NewChecklistsEditHandler(&mockClient{})(context.Background(), nil, ChecklistsEditParams{
				Peer: "@ann", MessageID: 3, Tasks: []ChecklistTaskEdit{{ID: 1, Text: text}}, ParseMode: mode, AllowRawMarkdown: allowRaw,
			})

			return err
		},
	}

	for name, run := range calls {
		err := run(telegram.ParseModePlain, "**bold**", nil)
		if !errors.Is(err, ErrPlainLooksLikeMarkdown) {
			t.Errorf("%s: plain markdown: err = %v", name, err)
		}

		err = run(telegram.ParseModePlain, "**bold**", new(true))
		if err != nil {
			t.Errorf("%s: allowed raw markdown: err = %v", name, err)
		}

		err = run(telegram.ParseModeCommonMark, "a", new(true))
		if !errors.Is(err, ErrAllowRawMarkdownWithoutPlain) || strings.Contains(err.Error(), "title") {
			t.Errorf("%s: allowRawMarkdown in commonmark: err = %v", name, err)
		}

		err = run(telegram.ParseModeCommonMark, "![x](tg://emoji?id=5)", nil)
		if !errors.Is(err, telegram.ErrCustomEmojiPlaceholder) {
			t.Errorf("%s: bad custom emoji: err = %v", name, err)
		}

		err = run(telegram.ParseModeCommonMark, "[x](a@example.com)", nil)
		if err == nil || !strings.Contains(err.Error(), "write an e-mail address as text") {
			t.Errorf("%s: link to an e-mail address: err = %v", name, err)
		}

		err = run(telegram.ParseModeCommonMark, "||a `c`||", nil)
		if err == nil || !strings.Contains(err.Error(), "would not hide it") {
			t.Errorf("%s: code in a spoiler: err = %v", name, err)
		}

		err = run("", "a", nil)
		if !errors.Is(err, ErrParseModeRequired) {
			t.Errorf("%s: no parseMode: err = %v", name, err)
		}
	}
}

// What the wrapper refuses before writing is the caller's mistake, not
// Telegram's answer.
func TestChecklistRefusals_AreValidationErrors(t *testing.T) {
	for _, refusal := range []error{
		telegram.ErrNotAChecklist, telegram.ErrChecklistTaskUnknown, telegram.ErrChecklistNoTasks,
		telegram.ErrChecklistBlank, telegram.ErrChecklistTaskLines, telegram.ErrChecklistFormatting,
		telegram.ErrChecklistNothingToAdd,
	} {
		err := telegramErr("failed", refusal)
		if !errors.Is(err, ErrValidation) || errors.Is(err, ErrTelegram) {
			t.Errorf("%v is not a validation error", refusal)
		}
	}
}

func TestExplainChecklistCodes(t *testing.T) {
	for code, want := range map[string]string{
		"TODO_ITEMS_TOO_MUCH":       "more tasks than Telegram allows",
		"TODO_ITEM_DUPLICATE":       "already taken",
		"MESSAGE_AUTHOR_REQUIRED":   "only its author",
		"TODO_COMPLETION_FORBIDDEN": "othersCanComplete",
		"TODO_APPEND_FORBIDDEN":     "othersCanAppend",
	} {
		err := wrapTelegramError(tgerr.New(400, code))
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q in it", code, err, want)
		}
	}
}
