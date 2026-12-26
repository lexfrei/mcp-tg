package tools

import (
	"fmt"
	"strings"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
)

// writeChecklistLines puts who completed a task before the task's text, so the
// text cannot pass for it.
func writeChecklistLines(buf *strings.Builder, list *telegram.Checklist) {
	if list == nil {
		return
	}

	fmt.Fprintf(buf, "checklist: %s\n", singleLine(list.Title))

	var allowed []string

	if list.OthersCanAppend {
		allowed = append(allowed, "add tasks")
	}

	if list.OthersCanComplete {
		allowed = append(allowed, "mark tasks")
	}

	if len(allowed) > 0 {
		fmt.Fprintf(buf, "others can: %s\n", strings.Join(allowed, ", "))
	}

	for idx := range list.Tasks {
		task := &list.Tasks[idx]
		state := "[ ]"

		if task.CompletedBy != nil {
			state = "[x] by " + servicePeer(task.CompletedBy) + " at " + formatTimestamp(task.CompletedAt)
		}

		fmt.Fprintf(buf, "task %d %s: %s\n", task.ID, state, singleLine(task.Text))
	}
}

func checklistDetails(action *telegram.ServiceAction) []string {
	details := make([]string, 0, len(action.CompletedTasks)+len(action.UncompletedTasks)+len(action.Tasks))

	for _, id := range action.CompletedTasks {
		details = append(details, fmt.Sprintf("#%d done", id))
	}

	for _, id := range action.UncompletedTasks {
		details = append(details, fmt.Sprintf("#%d not done", id))
	}

	// Without the escaping a task's text could close its quotes and add a task.
	escape := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	for _, task := range action.Tasks {
		details = append(details, fmt.Sprintf("#%d ", task.ID)+`"`+escape.Replace(singleLine(task.Text))+`"`)
	}

	return details
}
