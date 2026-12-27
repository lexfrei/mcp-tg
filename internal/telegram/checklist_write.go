package telegram

import (
	"context"
	"math"
	"slices"
	"strings"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

// ErrNotAChecklist is returned when a message carries no checklist.
var ErrNotAChecklist = errors.New("message is not a checklist")

// ErrChecklistTaskUnknown is returned for a task ID the checklist does not have.
var ErrChecklistTaskUnknown = errors.New("the checklist has no such task")

// ErrChecklistNoTasks is returned for a checklist that would hold no tasks.
var ErrChecklistNoTasks = errors.New("a checklist needs at least one task")

// ErrChecklistNothingToAdd is returned for a call that adds no tasks.
var ErrChecklistNothingToAdd = errors.New("name at least one task to add")

// ErrChecklistBlank is returned for a title or a task without text.
var ErrChecklistBlank = errors.New("the title and every task of a checklist need text")

// ErrChecklistTaskLines is returned for a task of several lines.
var ErrChecklistTaskLines = errors.New("a checklist task is one line of text")

// ErrChecklistFormatting is returned for formatting Telegram's own client
// library strips from a checklist.
var ErrChecklistFormatting = errors.New(
	"of the formatting parseMode offers, a checklist takes only bold, italic, underline, strikethrough, spoiler, custom emoji and dates",
)

// NewChecklist describes a checklist to create. Its tasks get the IDs 1, 2, 3
// and so on.
type NewChecklist struct {
	Title             string
	Tasks             []string
	OthersCanAppend   bool
	OthersCanComplete bool
}

// ChecklistTaskText is a new text for an existing task.
type ChecklistTaskText struct {
	ID   int
	Text string
}

// ChecklistEdit describes a change to a checklist; what it leaves out stays as
// it is, except formatting a checklist does not take, which is dropped.
type ChecklistEdit struct {
	Title             *string
	Tasks             []ChecklistTaskText
	RemoveTasks       []int
	OthersCanAppend   *bool
	OthersCanComplete *bool
	ParseMode         string
}

// SendChecklist posts a new checklist.
func (w *Wrapper) SendChecklist(ctx context.Context, peer InputPeer, list *NewChecklist, opts SendOpts) (*Message, error) {
	todo, err := newTodoList(list, opts.ParseMode)
	if err != nil {
		return nil, err
	}

	err = w.checkInChat(ctx, peer, opts.TopicID, opts.ReplyTo)
	if err != nil {
		return nil, err
	}

	randID, err := cryptoRandID()
	if err != nil {
		return nil, err
	}

	req := &tg.MessagesSendMediaRequest{
		Peer:     InputPeerToTG(peer),
		Media:    &tg.InputMediaTodo{Todo: *todo},
		RandomID: randID,
		Silent:   opts.Silent,
	}

	if reply := buildReplyTo(&opts); reply != nil {
		req.ReplyTo = reply
	}

	if opts.ScheduleDate > 0 {
		req.SetScheduleDate(opts.ScheduleDate)
	}

	applySendAs(opts.SendAs, req.SetSendAs)

	result, err := w.api.MessagesSendMedia(ctx, req)
	if err != nil {
		return nil, errors.Wrap(err, "sending checklist")
	}

	msg := echoOrSubmitted(messageFromUpdate(result, peer, randID, nil), 0, nil)
	if msg.Checklist == nil {
		msg.Checklist = submittedChecklist(todo, nil, everyText)
	}

	return msg, nil
}

// MarkChecklistTasks marks tasks as done and as not done. Tasks already in the
// state asked for are left out of the request, and with none left it is not
// sent: what Telegram does with them is not documented.
func (w *Wrapper) MarkChecklistTasks(ctx context.Context, peer InputPeer, msgID int, done, notDone []int) error {
	media, err := w.checklistMedia(ctx, peer, msgID)
	if err != nil {
		return err
	}

	for _, id := range slices.Concat(done, notDone) {
		if taskIndex(media.Todo.List, id) < 0 {
			return errors.Wrapf(ErrChecklistTaskUnknown, "task %d", id)
		}
	}

	isDone := func(id int) bool {
		return slices.ContainsFunc(media.Completions, func(completion tg.TodoCompletion) bool { return completion.ID == id })
	}
	req := &tg.MessagesToggleTodoCompletedRequest{
		Peer: InputPeerToTG(peer), MsgID: msgID,
		Completed:   slices.DeleteFunc(distinct(done), isDone),
		Incompleted: slices.DeleteFunc(distinct(notDone), func(id int) bool { return !isDone(id) }),
	}

	if len(req.Completed)+len(req.Incompleted) == 0 {
		return nil
	}

	_, err = w.api.MessagesToggleTodoCompleted(ctx, req)

	return errors.Wrap(err, "marking checklist tasks")
}

// AddChecklistTasks appends tasks and returns them with the IDs they got.
func (w *Wrapper) AddChecklistTasks(
	ctx context.Context, peer InputPeer, msgID int, tasks []string, parseMode string,
) ([]ChecklistTask, error) {
	if len(tasks) == 0 {
		return nil, ErrChecklistNothingToAdd
	}

	w.checklistMu.Lock()
	defer w.checklistMu.Unlock()

	media, err := w.checklistMedia(ctx, peer, msgID)
	if err != nil {
		return nil, err
	}

	items, err := todoItems(freeTaskIDs(media, len(tasks)), tasks, parseMode)
	if err != nil {
		return nil, err
	}

	result, err := w.api.MessagesAppendTodoList(ctx, &tg.MessagesAppendTodoListRequest{
		Peer: InputPeerToTG(peer), MsgID: msgID, List: items,
	})
	if err != nil {
		if tgerr.Is(err, "TODO_ITEM_DUPLICATE") && w.hasTasks(ctx, peer, msgID, items) {
			return submittedChecklist(&tg.TodoList{List: items}, nil, everyText).Tasks, nil
		}

		return nil, errors.Wrap(err, "adding checklist tasks")
	}

	if echo := editedMessageFromUpdate(result, msgID, peer); echo != nil && echo.Checklist != nil {
		added := slices.DeleteFunc(echo.Checklist.Tasks, func(task ChecklistTask) bool { return taskIndex(items, task.ID) < 0 })
		if len(added) == len(items) {
			return added, nil
		}
	}

	return submittedChecklist(&tg.TodoList{List: items}, nil, everyText).Tasks, nil
}

// hasTasks reports whether the checklist holds the items already. A resend
// below this layer meets the IDs its first copy took, and Telegram refuses it
// the same way it refuses an ID another client was faster to use.
func (w *Wrapper) hasTasks(ctx context.Context, peer InputPeer, msgID int, items []tg.TodoItem) bool {
	media, err := w.checklistMedia(ctx, peer, msgID)
	if err != nil {
		return false
	}

	for _, item := range items {
		idx := taskIndex(media.Todo.List, item.ID)
		if idx < 0 || strings.TrimSpace(media.Todo.List[idx].Title.Text) != strings.TrimSpace(item.Title.Text) {
			return false
		}
	}

	return true
}

// EditChecklist changes a checklist. Telegram takes the whole new list, so the
// current one is read first and what the edit leaves out is sent back with it.
func (w *Wrapper) EditChecklist(ctx context.Context, peer InputPeer, msgID int, edit *ChecklistEdit) (*Checklist, error) {
	w.checklistMu.Lock()
	defer w.checklistMu.Unlock()

	media, err := w.checklistMedia(ctx, peer, msgID)
	if err != nil {
		return nil, err
	}

	err = applyChecklistEdit(&media.Todo, edit)
	if err != nil {
		return nil, err
	}

	req := &tg.MessagesEditMessageRequest{Peer: InputPeerToTG(peer), ID: msgID}
	req.SetMedia(&tg.InputMediaTodo{Todo: media.Todo})

	result, err := w.api.MessagesEditMessage(ctx, req)
	if err != nil && !tgerr.Is(err, "MESSAGE_NOT_MODIFIED") {
		return nil, errors.Wrap(err, "editing checklist")
	}

	if echo := editedMessageFromUpdate(result, msgID, peer); echo != nil && echo.Checklist != nil {
		return echo.Checklist, nil
	}

	return submittedChecklist(&media.Todo, media.Completions, func(id int) bool {
		if id == titleText {
			return edit.Title != nil
		}

		return slices.ContainsFunc(edit.Tasks, func(task ChecklistTaskText) bool { return task.ID == id })
	}), nil
}

func applyChecklistEdit(todo *tg.TodoList, edit *ChecklistEdit) error {
	todo.Title.Entities = keptEntities(todo.Title.Entities)
	for idx := range todo.List {
		todo.List[idx].Title.Entities = keptEntities(todo.List[idx].Title.Entities)
	}

	err := removeTasks(todo, edit.RemoveTasks)
	if err != nil {
		return err
	}

	err = changeTasks(todo, edit.Tasks, edit.ParseMode)
	if err != nil {
		return err
	}

	if edit.Title != nil {
		todo.Title, err = checklistText(*edit.Title, edit.ParseMode)
		if err != nil {
			return errors.Wrap(err, "title")
		}
	}

	// Assigning the fields would not switch a flag off: the list was decoded, and
	// encoding only adds to the flag bits it came with.
	if edit.OthersCanAppend != nil {
		todo.SetOthersCanAppend(*edit.OthersCanAppend)
	}

	if edit.OthersCanComplete != nil {
		todo.SetOthersCanComplete(*edit.OthersCanComplete)
	}

	return nil
}

func removeTasks(todo *tg.TodoList, ids []int) error {
	for _, id := range distinct(ids) {
		idx := taskIndex(todo.List, id)
		if idx < 0 {
			return errors.Wrapf(ErrChecklistTaskUnknown, "task %d", id)
		}

		todo.List = slices.Delete(todo.List, idx, idx+1)
	}

	if len(todo.List) == 0 {
		return ErrChecklistNoTasks
	}

	return nil
}

func changeTasks(todo *tg.TodoList, changes []ChecklistTaskText, parseMode string) error {
	for _, change := range changes {
		idx := taskIndex(todo.List, change.ID)
		if idx < 0 {
			return errors.Wrapf(ErrChecklistTaskUnknown, "task %d", change.ID)
		}

		text, err := taskText(change.Text, parseMode)
		if err != nil {
			return errors.Wrapf(err, "task %d", change.ID)
		}

		todo.List[idx].Title = text
	}

	return nil
}

func (w *Wrapper) checklistMedia(ctx context.Context, peer InputPeer, msgID int) (*tg.MessageMediaToDo, error) {
	raw, err := w.getRawMessage(ctx, peer, msgID)
	if err != nil {
		return nil, err
	}

	media, ok := raw.Media.(*tg.MessageMediaToDo)
	if !ok {
		return nil, ErrNotAChecklist
	}

	return media, nil
}

func newTodoList(list *NewChecklist, parseMode string) (*tg.TodoList, error) {
	if len(list.Tasks) == 0 {
		return nil, ErrChecklistNoTasks
	}

	title, err := checklistText(list.Title, parseMode)
	if err != nil {
		return nil, errors.Wrap(err, "title")
	}

	ids := make([]int, len(list.Tasks))
	for idx := range ids {
		ids[idx] = idx + 1
	}

	items, err := todoItems(ids, list.Tasks, parseMode)
	if err != nil {
		return nil, err
	}

	return &tg.TodoList{
		Title: title, List: items, OthersCanAppend: list.OthersCanAppend, OthersCanComplete: list.OthersCanComplete,
	}, nil
}

func todoItems(ids []int, texts []string, parseMode string) ([]tg.TodoItem, error) {
	items := make([]tg.TodoItem, len(texts))

	for idx, text := range texts {
		title, err := taskText(text, parseMode)
		if err != nil {
			return nil, errors.Wrapf(err, "task %d of %d", idx+1, len(texts))
		}

		items[idx] = tg.TodoItem{ID: ids[idx], Title: title}
	}

	return items, nil
}

func taskText(source, parseMode string) (tg.TextWithEntities, error) {
	text, err := checklistText(source, parseMode)
	if err == nil && strings.ContainsAny(text.Text, "\r\n") {
		err = ErrChecklistTaskLines
	}

	return text, err
}

func checklistText(source, parseMode string) (tg.TextWithEntities, error) {
	var (
		text tg.TextWithEntities
		err  error
	)

	text.Text, text.Entities, err = ParseText(source, parseMode)

	switch {
	case err != nil:
		return text, err
	case strings.TrimSpace(text.Text) == "":
		return text, ErrChecklistBlank
	case len(keptEntities(text.Entities)) != len(text.Entities):
		return text, ErrChecklistFormatting
	default:
		return text, nil
	}
}

// keptEntities returns the entities TDLib leaves in a checklist when it sends
// one. The rest are the ones Telegram detects by itself and the ones a
// checklist does not take.
func keptEntities(entities []tg.MessageEntityClass) []tg.MessageEntityClass {
	return slices.DeleteFunc(slices.Clone(entities), func(entity tg.MessageEntityClass) bool {
		switch entity.(type) {
		case *tg.MessageEntityBold, *tg.MessageEntityItalic, *tg.MessageEntityUnderline, *tg.MessageEntityStrike,
			*tg.MessageEntitySpoiler, *tg.MessageEntityCustomEmoji, *tg.MessageEntityFormattedDate:
			return false
		default:
			return true
		}
	})
}

func distinct(ids []int) []int {
	return slices.Compact(slices.Sorted(slices.Values(ids)))
}

func taskIndex(items []tg.TodoItem, id int) int {
	return slices.IndexFunc(items, func(item tg.TodoItem) bool { return item.ID == id })
}

// freeTaskIDs returns count IDs above every one in use, or the lowest free ones
// once the highest possible ID is taken. A completion holds its ID too: it can
// outlive the task, and a new task under that ID could come out completed.
func freeTaskIDs(media *tg.MessageMediaToDo, count int) []int {
	used := make(map[int]bool)
	highest := 0

	for _, item := range media.Todo.List {
		used[item.ID] = true
		highest = max(highest, item.ID)
	}

	for _, completion := range media.Completions {
		used[completion.ID] = true
		highest = max(highest, completion.ID)
	}

	next := highest + 1
	if highest > math.MaxInt32-count {
		next = 1
	}

	ids := make([]int, 0, count)
	for ; len(ids) < count; next++ {
		if !used[next] {
			ids = append(ids, next)
		}
	}

	return ids
}

// titleText stands for the title where a text is named by its task ID, which is
// always positive.
const titleText = 0

func everyText(int) bool { return true }

// submittedChecklist stands in for an answer that carried no checklist. Custom
// emoji are left out of the texts the call set, as in echoOrSubmitted.
func submittedChecklist(todo *tg.TodoList, completions []tg.TodoCompletion, isSet func(id int) bool) *Checklist {
	list := *todo
	if isSet(titleText) {
		list.Title.Entities = withoutCustomEmoji(list.Title.Entities)
	}

	list.List = slices.Clone(list.List)

	for idx := range list.List {
		if isSet(list.List[idx].ID) {
			list.List[idx].Title.Entities = withoutCustomEmoji(list.List[idx].Title.Entities)
		}
	}

	return extractChecklist(&tg.MessageMediaToDo{Todo: list, Completions: completions})
}
