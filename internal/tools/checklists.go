package tools

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ErrChecklistNothingToSet is returned for a call that asks for no change.
var ErrChecklistNothingToSet = errors.New("nothing to change: name at least one task or setting")

// ErrChecklistMarkedTwice is returned when a task is to be both done and not done.
var ErrChecklistMarkedTwice = errors.New("a task is in both completed and uncompleted")

// ErrChecklistTaskTwice is returned when an edit gives a task two texts, or a
// text and its removal.
var ErrChecklistTaskTwice = errors.New("a task can be given one new text or be removed, not both or twice")

// ChecklistsCreateParams defines the parameters for the tg_checklists_create tool.
type ChecklistsCreateParams struct {
	Peer         string   `json:"peer"                   jsonschema:"@username, t.me/ link, or numeric ID"`
	Title        string   `json:"title"                  jsonschema:"Title of the checklist"`
	Tasks        []string `json:"tasks"                  jsonschema:"Texts of the tasks, one line each; they get the IDs 1, 2, 3 and so on"`
	ParseMode    string   `json:"parseMode"              jsonschema:"How the title and the tasks are formatted"`
	TopicID      *int     `json:"topicId,omitempty"      jsonschema:"Forum topic ID to send into"`
	ReplyTo      *int     `json:"replyTo,omitempty"      jsonschema:"Message ID to reply to"`
	Silent       *bool    `json:"silent,omitempty"       jsonschema:"Send without notification sound"`
	ScheduleDate *int     `json:"scheduleDate,omitempty" jsonschema:"Unix timestamp to schedule message for later delivery"`
	SendAs       *string  `json:"sendAs,omitempty"       jsonschema:"Post as this channel, from the send-as list. Omit for chat default"`

	ReplyToTask *int `json:"replyToTask,omitempty" jsonschema:"Checklist task ID to reply to in replyTo; an unknown one is silently dropped"`

	OthersCanAppend   *bool `json:"othersCanAppend,omitempty"   jsonschema:"Let others add tasks (default false)"`
	OthersCanComplete *bool `json:"othersCanComplete,omitempty" jsonschema:"Let others mark tasks as done or not done (default false)"`

	// AllowRawMarkdown skips the plain-mode markdown lint.
	AllowRawMarkdown *bool `json:"allowRawMarkdown,omitempty" jsonschema:"Send markdown-looking characters literally in plain mode"`
}

// ChecklistsCreateResult is the output of the tg_checklists_create tool.
type ChecklistsCreateResult struct {
	MessageID      int                 `json:"messageId"`
	EntitiesParsed int                 `json:"entitiesParsed"`
	Checklist      *telegram.Checklist `json:"checklist,omitempty"`
	Output         string              `json:"output"`
}

// NewChecklistsCreateHandler creates a handler for the tg_checklists_create tool.
func NewChecklistsCreateHandler(client telegram.Client) mcp.ToolHandlerFor[ChecklistsCreateParams, ChecklistsCreateResult] {
	return func(
		ctx context.Context,
		_ *mcp.CallToolRequest,
		params ChecklistsCreateParams,
	) (*mcp.CallToolResult, ChecklistsCreateResult, error) {
		peer, opts, err := prepareChecklistSend(ctx, client, &params)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, ChecklistsCreateResult{}, err
		}

		msg, err := client.SendChecklist(ctx, peer, &telegram.NewChecklist{
			Title: params.Title, Tasks: params.Tasks,
			OthersCanAppend: deref(params.OthersCanAppend), OthersCanComplete: deref(params.OthersCanComplete),
		}, opts)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, ChecklistsCreateResult{},
				sendErr("failed to send checklist", err, opts.SendAs)
		}

		output := "Checklist sent"
		if msg.ID != 0 {
			output = fmt.Sprintf("Checklist sent as message %d", msg.ID)
		}

		return nil, ChecklistsCreateResult{
			MessageID:      msg.ID,
			EntitiesParsed: checklistEntityCount(msg.Checklist, true, func(int) bool { return true }),
			Checklist:      msg.Checklist,
			Output:         withChecklist(output, msg.Checklist),
		}, nil
	}
}

func prepareChecklistSend(
	ctx context.Context, client telegram.Client, params *ChecklistsCreateParams,
) (telegram.InputPeer, telegram.SendOpts, error) {
	if params.Peer == "" {
		return telegram.InputPeer{}, telegram.SendOpts{}, validationErr(ErrPeerRequired)
	}

	err := validateChecklistTexts(params.ParseMode, params.AllowRawMarkdown, params.Title, params.Tasks)
	if err != nil {
		return telegram.InputPeer{}, telegram.SendOpts{}, err
	}

	peer, err := client.ResolvePeer(ctx, params.Peer)
	if err != nil {
		return telegram.InputPeer{}, telegram.SendOpts{}, telegramErr("failed to resolve peer", err)
	}

	opts, err := resolveSimpleSendOpts(ctx, client, peer, telegram.SendOpts{
		TopicID: deref(params.TopicID), ReplyTo: deref(params.ReplyTo), ReplyToTask: deref(params.ReplyToTask),
		ParseMode: normalizeParseMode(params.ParseMode), Silent: deref(params.Silent), ScheduleDate: deref(params.ScheduleDate),
	}, params.SendAs)

	return peer, opts, err
}

// ChecklistsCreateTool returns the MCP tool definition for tg_checklists_create.
func ChecklistsCreateTool() *mcp.Tool {
	return &mcp.Tool{
		Name: "tg_checklists_create",
		Description: "Send a checklist (to-do list) to a Telegram chat; needs Telegram Premium " +
			"(parseMode is required: 'plain', 'commonmark', 'markdownv2' or 'html')",
		InputSchema: textInputSchema[ChecklistsCreateParams](),
		Annotations: writeAnnotations(),
	}
}

// ChecklistsMarkParams defines the parameters for the tg_checklists_mark tool.
type ChecklistsMarkParams struct {
	Peer        string `json:"peer"                  jsonschema:"@username, t.me/ link, or numeric ID"`
	MessageID   int    `json:"messageId"             jsonschema:"ID of the message with the checklist"`
	Completed   []int  `json:"completed,omitempty"   jsonschema:"IDs of the tasks to mark as done"`
	Uncompleted []int  `json:"uncompleted,omitempty" jsonschema:"IDs of the tasks to mark as not done"`
}

// ChecklistsMarkResult is the output of the tg_checklists_mark tool.
type ChecklistsMarkResult struct {
	Output string `json:"output"`
}

// NewChecklistsMarkHandler creates a handler for the tg_checklists_mark tool.
func NewChecklistsMarkHandler(client telegram.Client) mcp.ToolHandlerFor[ChecklistsMarkParams, ChecklistsMarkResult] {
	return func(
		ctx context.Context,
		_ *mcp.CallToolRequest,
		params ChecklistsMarkParams,
	) (*mcp.CallToolResult, ChecklistsMarkResult, error) {
		err := validateChecklistMarks(&params)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, ChecklistsMarkResult{}, err
		}

		peer, err := resolveMessageTarget(ctx, client, params.Peer, params.MessageID)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, ChecklistsMarkResult{}, err
		}

		err = client.MarkChecklistTasks(ctx, peer, params.MessageID, params.Completed, params.Uncompleted)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, ChecklistsMarkResult{},
				telegramErr("failed to mark checklist tasks", err)
		}

		var marks []string

		if len(params.Completed) > 0 {
			marks = append(marks, fmt.Sprintf("completed %v", params.Completed))
		}

		if len(params.Uncompleted) > 0 {
			marks = append(marks, fmt.Sprintf("not completed %v", params.Uncompleted))
		}

		return nil, ChecklistsMarkResult{
			Output: fmt.Sprintf("Checklist in message %d: %s", params.MessageID, strings.Join(marks, ", ")),
		}, nil
	}
}

func validateChecklistMarks(params *ChecklistsMarkParams) error {
	if len(params.Completed)+len(params.Uncompleted) == 0 {
		return validationErr(ErrChecklistNothingToSet)
	}

	for _, id := range params.Uncompleted {
		if slices.Contains(params.Completed, id) {
			return validationErr(errors.Wrapf(ErrChecklistMarkedTwice, "task %d", id))
		}
	}

	return nil
}

// ChecklistsMarkTool returns the MCP tool definition for tg_checklists_mark.
func ChecklistsMarkTool() *mcp.Tool {
	return &mcp.Tool{
		Name: "tg_checklists_mark",
		Description: "Mark tasks of a Telegram checklist as done or not done, by task ID, in your own checklist or one whose " +
			"othersCanComplete is true; may need Telegram Premium",
		Annotations: idempotentAnnotations(),
	}
}

// ChecklistsAddTasksParams defines the parameters for the tg_checklists_add_tasks tool.
type ChecklistsAddTasksParams struct {
	Peer      string   `json:"peer"      jsonschema:"@username, t.me/ link, or numeric ID"`
	MessageID int      `json:"messageId" jsonschema:"ID of the message with the checklist"`
	Tasks     []string `json:"tasks"     jsonschema:"Texts of the new tasks, one line each"`
	ParseMode string   `json:"parseMode" jsonschema:"How the tasks are formatted"`

	// AllowRawMarkdown skips the plain-mode markdown lint.
	AllowRawMarkdown *bool `json:"allowRawMarkdown,omitempty" jsonschema:"Send markdown-looking characters literally in plain mode"`
}

// ChecklistsAddTasksResult is the output of the tg_checklists_add_tasks tool.
type ChecklistsAddTasksResult struct {
	MessageID      int                      `json:"messageId"`
	EntitiesParsed int                      `json:"entitiesParsed"`
	Tasks          []telegram.ChecklistTask `json:"tasks"`
	Output         string                   `json:"output"`
}

// NewChecklistsAddTasksHandler creates a handler for the tg_checklists_add_tasks tool.
func NewChecklistsAddTasksHandler(client telegram.Client) mcp.ToolHandlerFor[ChecklistsAddTasksParams, ChecklistsAddTasksResult] {
	return func(
		ctx context.Context,
		_ *mcp.CallToolRequest,
		params ChecklistsAddTasksParams,
	) (*mcp.CallToolResult, ChecklistsAddTasksResult, error) {
		err := validateChecklistTexts(params.ParseMode, params.AllowRawMarkdown, "", params.Tasks)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, ChecklistsAddTasksResult{}, err
		}

		peer, err := resolveMessageTarget(ctx, client, params.Peer, params.MessageID)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, ChecklistsAddTasksResult{}, err
		}

		added, err := client.AddChecklistTasks(ctx, peer, params.MessageID, params.Tasks, normalizeParseMode(params.ParseMode))
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, ChecklistsAddTasksResult{},
				telegramErr("failed to add checklist tasks", err)
		}

		return nil, ChecklistsAddTasksResult{
			MessageID:      params.MessageID,
			EntitiesParsed: checklistEntityCount(&telegram.Checklist{Tasks: added}, false, func(int) bool { return true }),
			Tasks:          added,
			Output: fmt.Sprintf("Tasks added to the checklist in message %d: %s", params.MessageID,
				strings.Join(checklistDetails(&telegram.ServiceAction{Tasks: added}), ", ")),
		}, nil
	}
}

// ChecklistsAddTasksTool returns the MCP tool definition for tg_checklists_add_tasks.
func ChecklistsAddTasksTool() *mcp.Tool {
	return &mcp.Tool{
		Name: "tg_checklists_add_tasks",
		Description: "Add tasks to the end of a Telegram checklist, your own or one whose othersCanAppend is true; " +
			"may need Telegram Premium " +
			"(parseMode is required: 'plain', 'commonmark', 'markdownv2' or 'html')",
		InputSchema: textInputSchema[ChecklistsAddTasksParams](),
		Annotations: writeAnnotations(),
	}
}

// ChecklistTaskEdit is a new text for one task.
type ChecklistTaskEdit struct {
	ID   int    `json:"id"   jsonschema:"ID of the task"`
	Text string `json:"text" jsonschema:"New text of the task, one line"`
}

// ChecklistsEditParams defines the parameters for the tg_checklists_edit tool.
type ChecklistsEditParams struct {
	Peer        string              `json:"peer"                  jsonschema:"@username, t.me/ link, or numeric ID"`
	MessageID   int                 `json:"messageId"             jsonschema:"ID of the message with the checklist"`
	Title       *string             `json:"title,omitempty"       jsonschema:"New title. Omit to keep it"`
	Tasks       []ChecklistTaskEdit `json:"tasks,omitempty"       jsonschema:"Existing tasks to reword; the others stay as they are"`
	RemoveTasks []int               `json:"removeTasks,omitempty" jsonschema:"IDs of the tasks to remove"`
	ParseMode   string              `json:"parseMode"             jsonschema:"How the title and the tasks are formatted"`

	OthersCanAppend   *bool `json:"othersCanAppend,omitempty"   jsonschema:"Whether others can add tasks. Omit to keep it"`
	OthersCanComplete *bool `json:"othersCanComplete,omitempty" jsonschema:"Whether others can mark tasks. Omit to keep it"`

	// AllowRawMarkdown skips the plain-mode markdown lint.
	AllowRawMarkdown *bool `json:"allowRawMarkdown,omitempty" jsonschema:"Send markdown-looking characters literally in plain mode"`
}

// ChecklistsEditResult is the output of the tg_checklists_edit tool.
type ChecklistsEditResult struct {
	MessageID      int                 `json:"messageId"`
	EntitiesParsed int                 `json:"entitiesParsed"`
	Checklist      *telegram.Checklist `json:"checklist,omitempty"`
	Output         string              `json:"output"`
}

// NewChecklistsEditHandler creates a handler for the tg_checklists_edit tool.
func NewChecklistsEditHandler(client telegram.Client) mcp.ToolHandlerFor[ChecklistsEditParams, ChecklistsEditResult] {
	return func(
		ctx context.Context,
		_ *mcp.CallToolRequest,
		params ChecklistsEditParams,
	) (*mcp.CallToolResult, ChecklistsEditResult, error) {
		edit, err := checklistEditFrom(&params)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, ChecklistsEditResult{}, err
		}

		peer, err := resolveMessageTarget(ctx, client, params.Peer, params.MessageID)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, ChecklistsEditResult{}, err
		}

		list, err := client.EditChecklist(ctx, peer, params.MessageID, edit)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, ChecklistsEditResult{}, telegramErr("failed to edit checklist", err)
		}

		reworded := func(id int) bool {
			return slices.ContainsFunc(params.Tasks, func(task ChecklistTaskEdit) bool { return task.ID == id })
		}

		return nil, ChecklistsEditResult{
			MessageID:      params.MessageID,
			EntitiesParsed: checklistEntityCount(list, params.Title != nil, reworded),
			Checklist:      list,
			Output:         withChecklist(fmt.Sprintf("Message %d has the requested checklist", params.MessageID), list),
		}, nil
	}
}

func checklistEditFrom(params *ChecklistsEditParams) (*telegram.ChecklistEdit, error) {
	if params.Title == nil && len(params.Tasks)+len(params.RemoveTasks) == 0 &&
		params.OthersCanAppend == nil && params.OthersCanComplete == nil {
		return nil, validationErr(ErrChecklistNothingToSet)
	}

	edit := &telegram.ChecklistEdit{
		Title: params.Title, RemoveTasks: params.RemoveTasks,
		OthersCanAppend: params.OthersCanAppend, OthersCanComplete: params.OthersCanComplete,
		ParseMode: normalizeParseMode(params.ParseMode),
	}
	texts := make([]string, len(params.Tasks))

	for idx, task := range params.Tasks {
		if slices.Contains(params.RemoveTasks, task.ID) ||
			slices.ContainsFunc(params.Tasks[:idx], func(earlier ChecklistTaskEdit) bool { return earlier.ID == task.ID }) {
			return nil, validationErr(errors.Wrapf(ErrChecklistTaskTwice, "task %d", task.ID))
		}

		texts[idx] = task.Text
		edit.Tasks = append(edit.Tasks, telegram.ChecklistTaskText(task))
	}

	return edit, validateChecklistTexts(params.ParseMode, params.AllowRawMarkdown, deref(params.Title), texts)
}

// ChecklistsEditTool returns the MCP tool definition for tg_checklists_edit.
func ChecklistsEditTool() *mcp.Tool {
	return &mcp.Tool{
		Name: "tg_checklists_edit",
		Description: "Edit a Telegram checklist this account sent: reword the title or tasks, remove tasks, " +
			"change what others may do (parseMode is required: 'plain', 'commonmark', 'markdownv2' or 'html')",
		InputSchema: textInputSchema[ChecklistsEditParams](),
		Annotations: idempotentAnnotations(),
	}
}

// validateChecklistTexts checks parseMode and every text of a checklist.
func validateChecklistTexts(parseMode string, allowRaw *bool, title string, tasks []string) error {
	err := validateParseMode(parseMode)
	if err != nil {
		return validationErr(err)
	}

	// An empty text can fail only on the mode itself, which no text is to blame for.
	err = validateTextMarkup(normalizeParseMode(parseMode), deref(allowRaw), "")
	if err != nil {
		return validationErr(err)
	}

	err = validateTextMarkup(normalizeParseMode(parseMode), deref(allowRaw), title)
	if err != nil {
		return validationErr(errors.Wrap(err, "title"))
	}

	for idx, task := range tasks {
		err = validateTextMarkup(normalizeParseMode(parseMode), deref(allowRaw), task)
		if err != nil {
			return validationErr(errors.Wrapf(err, "task %d of %d", idx+1, len(tasks)))
		}
	}

	return nil
}

// checklistEntityCount counts the formatting of the texts a call set, so that 0
// still means none of its markdown parsed when the checklist had some before.
func checklistEntityCount(list *telegram.Checklist, title bool, isSet func(taskID int) bool) int {
	if list == nil {
		return 0
	}

	count := 0
	if title {
		count = countFormatting(list.TitleEntities)
	}

	for _, task := range list.Tasks {
		if isSet(task.ID) {
			count += countFormatting(task.Entities)
		}
	}

	return count
}

func withChecklist(output string, list *telegram.Checklist) string {
	var buf strings.Builder

	buf.WriteString(output + "\n")
	writeChecklistLines(&buf, list)

	return strings.TrimRight(buf.String(), "\n")
}
