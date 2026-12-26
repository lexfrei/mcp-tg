package telegram

import "github.com/gotd/td/tg"

// Checklist is Telegram's to-do list, as a message carries it.
type Checklist struct {
	Title             string          `json:"title"`
	TitleEntities     []Entity        `json:"titleEntities,omitempty"`
	Tasks             []ChecklistTask `json:"tasks"`
	OthersCanAppend   bool            `json:"othersCanAppend"`
	OthersCanComplete bool            `json:"othersCanComplete"`
}

// ChecklistTask is one task of a checklist. CompletedBy is nil while the task
// is open, and always nil in ServiceAction.Tasks.
type ChecklistTask struct {
	ID          int      `json:"id"`
	Text        string   `json:"text"`
	Entities    []Entity `json:"entities,omitempty"`
	CompletedBy *PeerRef `json:"completedBy,omitempty"`
	CompletedAt int      `json:"completedAt,omitempty"` // Unix time
}

func extractChecklist(media tg.MessageMediaClass) *Checklist {
	raw, ok := media.(*tg.MessageMediaToDo)
	if !ok {
		return nil
	}

	list := &Checklist{
		Title:             raw.Todo.Title.Text,
		TitleEntities:     ConvertEntities(raw.Todo.Title.Entities),
		Tasks:             checklistTasks(raw.Todo.List),
		OthersCanAppend:   raw.Todo.OthersCanAppend,
		OthersCanComplete: raw.Todo.OthersCanComplete,
	}

	completions := make(map[int]tg.TodoCompletion, len(raw.Completions))
	for _, completion := range raw.Completions {
		completions[completion.ID] = completion
	}

	for idx := range list.Tasks {
		if completion, done := completions[list.Tasks[idx].ID]; done {
			list.Tasks[idx].CompletedBy = &PeerRef{Peer: extractPeerID(completion.CompletedBy)}
			list.Tasks[idx].CompletedAt = completion.Date
		}
	}

	return list
}

func checklistTasks(raw []tg.TodoItem) []ChecklistTask {
	tasks := make([]ChecklistTask, len(raw))
	for idx, item := range raw {
		tasks[idx] = ChecklistTask{ID: item.ID, Text: item.Title.Text, Entities: ConvertEntities(item.Title.Entities)}
	}

	return tasks
}

func fillChecklistRefs(list *Checklist, users, chats map[int64]peerRef) {
	if list == nil {
		return
	}

	for idx := range list.Tasks {
		fillPeerRef(list.Tasks[idx].CompletedBy, users, chats)
	}
}

func checklistAction(action tg.MessageActionClass) *ServiceAction {
	switch typed := action.(type) {
	case *tg.MessageActionTodoCompletions:
		return &ServiceAction{
			Action: ServiceChecklistTasksMarked, CompletedTasks: typed.Completed, UncompletedTasks: typed.Incompleted,
		}
	case *tg.MessageActionTodoAppendTasks:
		return &ServiceAction{Action: ServiceChecklistTasksAdded, Tasks: checklistTasks(typed.List)}
	default:
		return nil
	}
}
