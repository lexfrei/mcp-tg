package telegram

import (
	"context"
	"maps"
	"math"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"golang.org/x/sync/errgroup"
)

// todoInvoker serves the checklist in reads, the last entry for every read
// after it, and records the requests that write as Telegram decodes them.
type todoInvoker struct {
	reads    []tg.MessageMediaClass
	owner    int64
	writeErr error
	echo     tg.UpdatesClass

	readCount int
	sent      *tg.MessagesSendMediaRequest
	appended  *tg.MessagesAppendTodoListRequest
	toggled   *tg.MessagesToggleTodoCompletedRequest
	edited    *tg.MessagesEditMessageRequest
}

func (inv *todoInvoker) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	var err error

	switch input.(type) {
	case *tg.MessagesGetMessagesRequest:
		media := inv.reads[min(inv.readCount, len(inv.reads)-1)]
		inv.readCount++
		msg := &tg.Message{ID: 3, PeerID: &tg.PeerUser{UserID: inv.owner}}
		msg.SetMedia(media)

		return encodeAndDecode(&tg.MessagesMessages{Messages: []tg.MessageClass{msg}}, output)
	case *tg.MessagesSendMediaRequest:
		inv.sent = new(tg.MessagesSendMediaRequest)
		err = encodeAndDecode(input, inv.sent)
	case *tg.MessagesAppendTodoListRequest:
		inv.appended = new(tg.MessagesAppendTodoListRequest)
		err = encodeAndDecode(input, inv.appended)
	case *tg.MessagesToggleTodoCompletedRequest:
		inv.toggled = new(tg.MessagesToggleTodoCompletedRequest)
		err = encodeAndDecode(input, inv.toggled)
	case *tg.MessagesEditMessageRequest:
		inv.edited = new(tg.MessagesEditMessageRequest)
		err = encodeAndDecode(input, inv.edited)
	default:
		return errors.Wrapf(errUnexpectedRequest, "%T", input)
	}

	if err != nil {
		return err
	}

	if inv.writeErr != nil {
		return inv.writeErr
	}

	return encodeAndDecode(inv.echo, output)
}

func (inv *todoInvoker) wrote() bool {
	return inv.sent != nil || inv.appended != nil || inv.toggled != nil || inv.edited != nil
}

func groceriesInvoker() *todoInvoker {
	return &todoInvoker{reads: []tg.MessageMediaClass{groceries()}, owner: 5, echo: &tg.Updates{}}
}

func editEcho(media tg.MessageMediaClass) *tg.Updates {
	msg := &tg.Message{ID: 3, PeerID: &tg.PeerUser{UserID: 5}}
	msg.SetMedia(media)

	return &tg.Updates{Updates: []tg.UpdateClass{&tg.UpdateEditMessage{Message: msg}}}
}

func TestSendChecklist(t *testing.T) {
	inv := groceriesInvoker()
	identity := InputPeer{Type: PeerChannel, ID: 9, AccessHash: 90}

	msg, err := newWrapperWithInvoker(inv).SendChecklist(t.Context(), scopePeer, &NewChecklist{
		Title: "**Trip** ![🙂](tg://emoji?id=5)", Tasks: []string{"Pack", "*Buy* tickets"},
		OthersCanAppend: true, OthersCanComplete: true,
	}, SendOpts{
		ParseMode: ParseModeCommonMark, Silent: true, ScheduleDate: 1900000000, SendAs: &identity,
		TopicID: 4, ReplyTo: 7, ReplyToTask: 3,
	})
	if err != nil {
		t.Fatalf("SendChecklist: %v", err)
	}

	want := tg.TodoList{
		Flags: inv.sent.Media.(*tg.InputMediaTodo).Todo.Flags, OthersCanAppend: true, OthersCanComplete: true,
		Title: tg.TextWithEntities{Text: "Trip 🙂", Entities: []tg.MessageEntityClass{
			&tg.MessageEntityBold{Length: 4}, &tg.MessageEntityCustomEmoji{Offset: 5, Length: 2, DocumentID: 5},
		}},
		List: []tg.TodoItem{
			{ID: 1, Title: tg.TextWithEntities{Text: "Pack"}},
			{ID: 2, Title: tg.TextWithEntities{Text: "Buy tickets", Entities: []tg.MessageEntityClass{&tg.MessageEntityItalic{Length: 3}}}},
		},
	}
	if got := inv.sent.Media.(*tg.InputMediaTodo).Todo; !reflect.DeepEqual(got, want) {
		t.Errorf("todo = %+v, want %+v", got, want)
	}

	date, _ := inv.sent.GetScheduleDate()
	if _, posted := inv.sent.GetSendAs(); !posted || !inv.sent.Silent || date != 1900000000 || inv.sent.RandomID == 0 {
		t.Errorf("request = %+v, want the options on it", inv.sent)
	}

	reply, _ := inv.sent.ReplyTo.(*tg.InputReplyToMessage)
	if reply == nil || reply.ReplyToMsgID != 7 || reply.TopMsgID != 4 || reply.TodoItemID != 3 {
		t.Errorf("reply = %+v, want task 3 of message 7 in topic 4", inv.sent.ReplyTo)
	}

	// The reply had no message to read, so the submitted list stands in for it,
	// without the custom emoji Telegram may have dropped.
	if msg.Checklist == nil || len(msg.Checklist.Tasks) != 2 || len(msg.Checklist.TitleEntities) != 1 ||
		msg.Checklist.TitleEntities[0].Type != EntityTypeBold {
		t.Errorf("checklist = %+v, want the submitted one", msg.Checklist)
	}
}

// What Telegram stored wins over what was sent.
func TestSendChecklist_ReportsTheEcho(t *testing.T) {
	inv := groceriesInvoker()
	raw := &tg.Message{ID: 40, PeerID: &tg.PeerUser{UserID: 5}}
	raw.SetMedia(groceries())
	inv.echo = &tg.Updates{Updates: []tg.UpdateClass{&tg.UpdateNewMessage{Message: raw}}}

	msg, err := newWrapperWithInvoker(inv).SendChecklist(t.Context(), scopePeer,
		&NewChecklist{Title: "Other", Tasks: []string{"a"}}, SendOpts{})
	if err != nil || msg.ID != 40 || msg.Checklist.Title != "Groceries" {
		t.Errorf("message = %+v, err = %v, want the echoed checklist", msg, err)
	}
}

func TestSendChecklist_RefusesBadText(t *testing.T) {
	for name, tc := range map[string]struct {
		list NewChecklist
		want error
	}{
		"no tasks":      {NewChecklist{Title: "t"}, ErrChecklistNoTasks},
		"blank title":   {NewChecklist{Title: " ", Tasks: []string{"a"}}, ErrChecklistBlank},
		"blank task":    {NewChecklist{Title: "t", Tasks: []string{"a", "\t"}}, ErrChecklistBlank},
		"two lines":     {NewChecklist{Title: "t", Tasks: []string{"a\nb"}}, ErrChecklistTaskLines},
		"link":          {NewChecklist{Title: "t", Tasks: []string{"[a](https://example.com)"}}, ErrChecklistFormatting},
		"code in title": {NewChecklist{Title: "`t`", Tasks: []string{"a"}}, ErrChecklistFormatting},
	} {
		inv := groceriesInvoker()

		_, err := newWrapperWithInvoker(inv).SendChecklist(t.Context(), scopePeer, &tc.list, SendOpts{ParseMode: ParseModeCommonMark})
		if !errors.Is(err, tc.want) || inv.wrote() {
			t.Errorf("%s: err = %v, sent %v, want %v before any send", name, err, inv.wrote(), tc.want)
		}
	}
}

func TestMarkChecklistTasks(t *testing.T) {
	for name, tc := range map[string]struct {
		done, open         []int
		wantDone, wantOpen []int
	}{
		"both ways":           {[]int{4}, []int{1}, []int{4}, []int{1}},
		"leaves out a no-op":  {[]int{1, 4}, nil, []int{4}, nil},
		"an ID named twice":   {[]int{4, 4}, []int{1, 1}, []int{4}, []int{1}},
		"nothing left to ask": {[]int{1, 5}, []int{4}, nil, nil},
	} {
		inv := groceriesInvoker()

		err := newWrapperWithInvoker(inv).MarkChecklistTasks(t.Context(), scopePeer, 3, tc.done, tc.open)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}

		if tc.wantDone == nil && tc.wantOpen == nil {
			if inv.wrote() {
				t.Errorf("%s: sent %+v, want no request", name, inv.toggled)
			}

			continue
		}

		if inv.toggled == nil || inv.toggled.MsgID != 3 ||
			!slices.Equal(inv.toggled.Completed, tc.wantDone) || !slices.Equal(inv.toggled.Incompleted, tc.wantOpen) {
			t.Errorf("%s: toggled = %+v, want done %v, open %v", name, inv.toggled, tc.wantDone, tc.wantOpen)
		}
	}
}

// Task 9 was removed from the list, but its completion is still there: a new
// task under that ID could come out completed.
func TestAddChecklistTasks_TakesUnusedIDs(t *testing.T) {
	inv := groceriesInvoker()

	added, err := newWrapperWithInvoker(inv).AddChecklistTasks(t.Context(), scopePeer, 3, []string{"Tea", "**Jam**"}, ParseModeCommonMark)
	if err != nil {
		t.Fatalf("AddChecklistTasks: %v", err)
	}

	want := []tg.TodoItem{
		{ID: 10, Title: tg.TextWithEntities{Text: "Tea"}},
		{ID: 11, Title: tg.TextWithEntities{Text: "Jam", Entities: []tg.MessageEntityClass{&tg.MessageEntityBold{Length: 3}}}},
	}
	if !reflect.DeepEqual(inv.appended.List, want) || inv.appended.MsgID != 3 {
		t.Errorf("appended = %+v, want %+v", inv.appended, want)
	}

	if !reflect.DeepEqual(added, checklistTasks(want)) {
		t.Errorf("added = %+v, want %+v", added, checklistTasks(want))
	}

	full := groceries()
	full.Todo.List = []tg.TodoItem{{ID: 1}, {ID: math.MaxInt32}}
	inv.reads = []tg.MessageMediaClass{full}

	added, err = newWrapperWithInvoker(inv).AddChecklistTasks(t.Context(), scopePeer, 3, []string{"a", "b"}, ParseModePlain)
	if err != nil || added[0].ID != 2 || added[1].ID != 3 {
		t.Errorf("added = %+v, err = %v, want IDs 2 and 3 once the highest is taken", added, err)
	}
}

func TestAddChecklistTasks_NeedsATask(t *testing.T) {
	inv := groceriesInvoker()

	_, err := newWrapperWithInvoker(inv).AddChecklistTasks(t.Context(), scopePeer, 3, nil, ParseModePlain)
	if !errors.Is(err, ErrChecklistNothingToAdd) || inv.wrote() {
		t.Errorf("err = %v, wrote %v, want ErrChecklistNothingToAdd before any write", err, inv.wrote())
	}
}

func TestAddChecklistTasks_ReportsTheEcho(t *testing.T) {
	stored := groceries()
	stored.Todo.List = append(stored.Todo.List, tg.TodoItem{ID: 10, Title: tg.TextWithEntities{Text: "stored"}})

	inv := groceriesInvoker()
	inv.echo = editEcho(stored)

	added, err := newWrapperWithInvoker(inv).AddChecklistTasks(t.Context(), scopePeer, 3, []string{"sent"}, ParseModePlain)
	if err != nil || len(added) != 1 || added[0].Text != "stored" {
		t.Errorf("added = %+v, err = %v, want the task as Telegram stored it", added, err)
	}
}

// Telegram refuses a repeated task ID. When the first copy of the request
// landed and only its answer was lost, the tasks are there and the call is
// done; when another client took the ID, they are not.
func TestAddChecklistTasks_DuplicateIDs(t *testing.T) {
	landed, taken := groceries(), groceries()
	landed.Todo.List = append(landed.Todo.List, tg.TodoItem{ID: 10, Title: tg.TextWithEntities{Text: "Tea"}})
	taken.Todo.List = append(taken.Todo.List, tg.TodoItem{ID: 10, Title: tg.TextWithEntities{Text: "Rope"}})

	for name, after := range map[string]tg.MessageMediaClass{"landed": landed, "taken": taken} {
		inv := groceriesInvoker()
		inv.reads = append(inv.reads, after)
		inv.writeErr = tgerr.New(400, "TODO_ITEM_DUPLICATE")

		added, err := newWrapperWithInvoker(inv).AddChecklistTasks(t.Context(), scopePeer, 3, []string{"Tea"}, ParseModePlain)

		switch name {
		case "landed":
			if err != nil || len(added) != 1 || added[0].ID != 10 {
				t.Errorf("landed: added = %+v, err = %v, want success", added, err)
			}
		default:
			if !tgerr.Is(err, "TODO_ITEM_DUPLICATE") {
				t.Errorf("taken: err = %v, want TODO_ITEM_DUPLICATE", err)
			}
		}
	}
}

func TestEditChecklist_ChangesOnlyWhatIsNamed(t *testing.T) {
	current := groceries()
	wantTitle := current.Todo.Title
	current.Todo.Title.Entities = append(slices.Clone(wantTitle.Entities), &tg.MessageEntityURL{Length: 3})
	current.Todo.List[1].Title.Entities = append(current.Todo.List[1].Title.Entities, &tg.MessageEntityURL{Length: 3})

	inv := groceriesInvoker()
	inv.reads = []tg.MessageMediaClass{current}

	list, err := newWrapperWithInvoker(inv).EditChecklist(t.Context(), scopePeer, 3, &ChecklistEdit{
		Tasks:       []ChecklistTaskText{{ID: 1, Text: "Oat milk"}},
		RemoveTasks: []int{5}, OthersCanAppend: new(true), OthersCanComplete: new(false), ParseMode: ParseModePlain,
	})
	if err != nil {
		t.Fatalf("EditChecklist: %v", err)
	}

	media, ok := inv.edited.Media.(*tg.InputMediaTodo)
	if !ok || inv.edited.ID != 3 {
		t.Fatalf("edited = %+v, want the checklist of message 3", inv.edited)
	}

	// An entity Telegram detects by itself is not sent back.
	wantList := []tg.TodoItem{
		{ID: 1, Title: tg.TextWithEntities{Text: "Oat milk"}},
		{ID: 4, Title: tg.TextWithEntities{Text: "Rye bread", Entities: []tg.MessageEntityClass{&tg.MessageEntityItalic{Length: 3}}}},
	}
	if !reflect.DeepEqual(media.Todo.List, wantList) || !reflect.DeepEqual(media.Todo.Title, wantTitle) ||
		!media.Todo.OthersCanAppend || media.Todo.OthersCanComplete {
		t.Errorf("todo = %+v", media.Todo)
	}

	if len(list.Tasks) != 2 || list.Tasks[0].Text != "Oat milk" || list.Tasks[0].CompletedBy == nil {
		t.Errorf("list = %+v, want the edited list with the completion of task 1 kept", list)
	}
}

func TestEditChecklist_SetsWhatOthersMayDo(t *testing.T) {
	for _, allowed := range []bool{true, false} {
		stored := groceries()
		stored.Todo.OthersCanAppend, stored.Todo.OthersCanComplete = !allowed, !allowed

		inv := groceriesInvoker()
		inv.reads = []tg.MessageMediaClass{stored}

		_, err := newWrapperWithInvoker(inv).EditChecklist(t.Context(), scopePeer, 3,
			&ChecklistEdit{OthersCanAppend: &allowed, OthersCanComplete: &allowed})
		if err != nil {
			t.Fatalf("EditChecklist: %v", err)
		}

		media, ok := inv.edited.Media.(*tg.InputMediaTodo)
		if !ok || media.Todo.OthersCanAppend != allowed || media.Todo.OthersCanComplete != allowed {
			t.Errorf("sent %+v, want both flags %v", inv.edited.Media, allowed)
		}
	}
}

// checklistStore keeps the checklist the writes leave, and holds an answer to a
// read back until another read arrives or a moment passes.
type checklistStore struct {
	mu    sync.Mutex
	todo  tg.TodoList
	reads int
}

func (store *checklistStore) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	switch input.(type) {
	case *tg.MessagesGetMessagesRequest:
		msg := &tg.Message{ID: 3, PeerID: &tg.PeerUser{UserID: 5}}

		store.mu.Lock()
		msg.SetMedia(&tg.MessageMediaToDo{Todo: store.todo})
		store.reads++
		seen := store.reads
		store.mu.Unlock()

		for range 20 {
			time.Sleep(5 * time.Millisecond)

			store.mu.Lock()
			overtaken := store.reads > seen
			store.mu.Unlock()

			if overtaken {
				break
			}
		}

		return encodeAndDecode(&tg.MessagesMessages{Messages: []tg.MessageClass{msg}}, output)
	case *tg.MessagesAppendTodoListRequest:
		var req tg.MessagesAppendTodoListRequest

		err := encodeAndDecode(input, &req)
		if err != nil {
			return err
		}

		store.mu.Lock()
		store.todo.List = slices.Concat(store.todo.List, req.List)
		store.mu.Unlock()
	case *tg.MessagesEditMessageRequest:
		var req tg.MessagesEditMessageRequest

		err := encodeAndDecode(input, &req)
		if err != nil {
			return err
		}

		media, ok := req.Media.(*tg.InputMediaTodo)
		if !ok {
			return errors.Wrapf(errUnexpectedRequest, "%T", req.Media)
		}

		store.mu.Lock()
		store.todo = media.Todo
		store.mu.Unlock()
	default:
		return errors.Wrapf(errUnexpectedRequest, "%T", input)
	}

	return encodeAndDecode(&tg.Updates{}, output)
}

func TestChecklistWrites_ConcurrentCallsKeepEachOther(t *testing.T) {
	store := &checklistStore{todo: groceries().Todo}
	wrapper := newWrapperWithInvoker(store)

	var group errgroup.Group

	for _, id := range []int{1, 4} {
		group.Go(func() error {
			_, err := wrapper.EditChecklist(t.Context(), scopePeer, 3, &ChecklistEdit{Tasks: []ChecklistTaskText{{ID: id, Text: "new"}}})

			return err
		})
	}

	for range 2 {
		group.Go(func() error {
			_, err := wrapper.AddChecklistTasks(t.Context(), scopePeer, 3, []string{"added"}, ParseModePlain)

			return err
		})
	}

	err := group.Wait()
	if err != nil {
		t.Fatalf("write: %v", err)
	}

	texts := make(map[int]string)
	for _, item := range store.todo.List {
		texts[item.ID] = item.Title.Text
	}

	want := map[int]string{1: "new", 4: "new", 5: "Eggs", 6: "added", 7: "added"}
	if !maps.Equal(texts, want) || len(store.todo.List) != len(want) {
		t.Errorf("list = %+v, want every change in it", store.todo.List)
	}
}

func TestEditChecklist_RemovesATaskNamedTwice(t *testing.T) {
	inv := groceriesInvoker()

	list, err := newWrapperWithInvoker(inv).EditChecklist(t.Context(), scopePeer, 3, &ChecklistEdit{RemoveTasks: []int{5, 5}})
	if err != nil || len(list.Tasks) != 2 {
		t.Errorf("list = %+v, err = %v, want one task removed", list, err)
	}
}

// Telegram may have dropped a custom emoji this call sent, but not one the
// checklist already had.
func TestEditChecklist_WithoutAnEchoKeepsStoredEmoji(t *testing.T) {
	emoji := []tg.MessageEntityClass{&tg.MessageEntityCustomEmoji{Length: 2, DocumentID: 5}}
	stored := groceries()
	stored.Todo.Title = tg.TextWithEntities{Text: "🙂", Entities: emoji}
	stored.Todo.List[1].Title = tg.TextWithEntities{Text: "🙂", Entities: emoji}

	inv := groceriesInvoker()
	inv.reads = []tg.MessageMediaClass{stored}
	inv.writeErr = tgerr.New(400, "MESSAGE_NOT_MODIFIED")

	list, err := newWrapperWithInvoker(inv).EditChecklist(t.Context(), scopePeer, 3, &ChecklistEdit{
		Tasks: []ChecklistTaskText{{ID: 1, Text: "![🙂](tg://emoji?id=5)"}}, ParseMode: ParseModeCommonMark,
	})
	if err != nil {
		t.Fatalf("EditChecklist: %v", err)
	}

	if len(list.TitleEntities) != 1 || len(list.Tasks[1].Entities) != 1 || len(list.Tasks[0].Entities) != 0 {
		t.Errorf("list = %+v, want the custom emoji of the untouched texts only", list)
	}

	list, err = newWrapperWithInvoker(inv).EditChecklist(t.Context(), scopePeer, 3, &ChecklistEdit{
		Title: new("![🙂](tg://emoji?id=5)"), ParseMode: ParseModeCommonMark,
	})
	if err != nil || len(list.TitleEntities) != 0 || len(list.Tasks[1].Entities) != 1 {
		t.Errorf("list = %+v, err = %v, want no custom emoji in the new title", list, err)
	}
}

func TestAddChecklistTasks_FallsBackOnAPartialEcho(t *testing.T) {
	stored := groceries()
	stored.Todo.List = append(stored.Todo.List, tg.TodoItem{ID: 10, Title: tg.TextWithEntities{Text: "stored"}})

	inv := groceriesInvoker()
	inv.echo = editEcho(stored)

	added, err := newWrapperWithInvoker(inv).AddChecklistTasks(t.Context(), scopePeer, 3, []string{"a", "b"}, ParseModePlain)
	if err != nil || len(added) != 2 || added[0].Text != "a" || added[1].ID != 11 {
		t.Errorf("added = %+v, err = %v, want both submitted tasks", added, err)
	}
}

func TestAddChecklistTasks_DuplicateIDsWithoutASecondRead(t *testing.T) {
	inv := groceriesInvoker()
	inv.reads = append(inv.reads, &tg.MessageMediaEmpty{})
	inv.writeErr = tgerr.New(400, "TODO_ITEM_DUPLICATE")

	_, err := newWrapperWithInvoker(inv).AddChecklistTasks(t.Context(), scopePeer, 3, []string{"a"}, ParseModePlain)
	if !tgerr.Is(err, "TODO_ITEM_DUPLICATE") {
		t.Errorf("err = %v, want the refusal of the write", err)
	}
}

func TestEditChecklist_ReportsTheEcho(t *testing.T) {
	stored := groceries()
	stored.Todo.Title.Text = "stored"

	inv := groceriesInvoker()
	inv.echo = editEcho(stored)

	list, err := newWrapperWithInvoker(inv).EditChecklist(t.Context(), scopePeer, 3, &ChecklistEdit{Title: new("sent")})
	if err != nil || list.Title != "stored" {
		t.Errorf("list = %+v, err = %v, want the checklist as Telegram stored it", list, err)
	}
}

func TestEditChecklist_TitleAndRefusals(t *testing.T) {
	inv := groceriesInvoker()
	inv.writeErr = tgerr.New(400, "MESSAGE_NOT_MODIFIED")

	list, err := newWrapperWithInvoker(inv).EditChecklist(t.Context(), scopePeer, 3, &ChecklistEdit{Title: new("Food")})
	if err != nil || list.Title != "Food" {
		t.Errorf("list = %+v, err = %v, want an unchanged message reported as edited", list, err)
	}

	for name, tc := range map[string]struct {
		edit ChecklistEdit
		want error
	}{
		"unknown task":   {ChecklistEdit{Tasks: []ChecklistTaskText{{ID: 7, Text: "a"}}}, ErrChecklistTaskUnknown},
		"unknown remove": {ChecklistEdit{RemoveTasks: []int{9}}, ErrChecklistTaskUnknown},
		"remove all":     {ChecklistEdit{RemoveTasks: []int{1, 4, 5}}, ErrChecklistNoTasks},
		"blank title":    {ChecklistEdit{Title: new("")}, ErrChecklistBlank},
	} {
		inv := groceriesInvoker()

		_, err := newWrapperWithInvoker(inv).EditChecklist(t.Context(), scopePeer, 3, &tc.edit)
		if !errors.Is(err, tc.want) || inv.wrote() {
			t.Errorf("%s: err = %v, wrote %v, want %v before any write", name, err, inv.wrote(), tc.want)
		}
	}
}

// Outside a channel an ID names a message of the whole account, so every write
// reads the message first and refuses one that is not this chat's checklist.
func TestChecklistWrites_RefuseAnotherMessage(t *testing.T) {
	writes := map[string]func(wrap *Wrapper) error{
		"mark": func(wrap *Wrapper) error {
			return wrap.MarkChecklistTasks(t.Context(), scopePeer, 3, []int{4}, nil)
		},
		"add": func(wrap *Wrapper) error {
			_, err := wrap.AddChecklistTasks(t.Context(), scopePeer, 3, []string{"a"}, ParseModePlain)

			return err
		},
		"edit": func(wrap *Wrapper) error {
			_, err := wrap.EditChecklist(t.Context(), scopePeer, 3, &ChecklistEdit{Title: new("a")})

			return err
		},
	}

	for name, write := range writes {
		foreign := groceriesInvoker()
		foreign.owner = 6

		err := write(newWrapperWithInvoker(foreign))
		if err == nil || foreign.wrote() {
			t.Errorf("%s: err = %v, wrote %v, want another chat's message refused", name, err, foreign.wrote())
		}

		poll := groceriesInvoker()
		poll.reads = []tg.MessageMediaClass{&tg.MessageMediaContact{}}

		err = write(newWrapperWithInvoker(poll))
		if !errors.Is(err, ErrNotAChecklist) || poll.wrote() {
			t.Errorf("%s: err = %v, wrote %v, want ErrNotAChecklist", name, err, poll.wrote())
		}
	}

	inv := groceriesInvoker()

	err := newWrapperWithInvoker(inv).MarkChecklistTasks(t.Context(), scopePeer, 3, []int{4}, []int{9})
	if !errors.Is(err, ErrChecklistTaskUnknown) || inv.wrote() {
		t.Errorf("err = %v, want ErrChecklistTaskUnknown before any write", err)
	}
}
