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
