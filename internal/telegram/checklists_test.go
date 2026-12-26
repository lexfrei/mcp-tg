package telegram

import (
	"reflect"
	"testing"

	"github.com/gotd/td/tg"
)

func groceries() *tg.MessageMediaToDo {
	media := &tg.MessageMediaToDo{Todo: tg.TodoList{
		OthersCanComplete: true,
		Title: tg.TextWithEntities{
			Text: "Groceries", Entities: []tg.MessageEntityClass{&tg.MessageEntityBold{Length: 9}},
		},
		List: []tg.TodoItem{
			{ID: 1, Title: tg.TextWithEntities{Text: "Milk"}},
			{ID: 4, Title: tg.TextWithEntities{
				Text: "Rye bread", Entities: []tg.MessageEntityClass{&tg.MessageEntityItalic{Length: 3}},
			}},
			{ID: 5, Title: tg.TextWithEntities{Text: "Eggs"}},
		},
	}}
	media.SetCompletions([]tg.TodoCompletion{
		{ID: 5, CompletedBy: &tg.PeerChannel{ChannelID: 8}, Date: 1700000100},
		{ID: 1, CompletedBy: &tg.PeerUser{UserID: 8}, Date: 1700000000},
		{ID: 9, CompletedBy: &tg.PeerUser{UserID: 7}, Date: 1700000200},
	})

	return media
}

func groceriesRead(bob, team PeerRef) *Checklist {
	return &Checklist{
		Title:         "Groceries",
		TitleEntities: []Entity{{Type: EntityTypeBold, Length: 9}},
		Tasks: []ChecklistTask{
			{ID: 1, Text: "Milk", CompletedBy: &bob, CompletedAt: 1700000000},
			{ID: 4, Text: "Rye bread", Entities: []Entity{{Type: EntityTypeItalic, Length: 3}}},
			{ID: 5, Text: "Eggs", CompletedBy: &team, CompletedAt: 1700000100},
		},
		OthersCanComplete: true,
	}
}

func TestConvertMessage_ReadsAChecklist(t *testing.T) {
	got := ConvertMessage(&tg.Message{ID: 3, Media: groceries()})

	if got.Type != MessageTypeChecklist || got.Text != "" {
		t.Errorf("type %q, text %q, want a checklist without text", got.Type, got.Text)
	}

	if want := groceriesRead(userRefTo(8), *channelRefTo(8)); !reflect.DeepEqual(got.Checklist, want) {
		t.Errorf("checklist = %+v, want %+v", got.Checklist, want)
	}

	if other := ConvertMessage(&tg.Message{ID: 4, Media: &tg.MessageMediaPoll{}}); other.Checklist != nil {
		t.Errorf("a poll carries a checklist: %+v", other.Checklist)
	}
}

// Names come from the reply's own users and chats: a user and a channel may share an ID.
func TestChecklist_NamesWhoCompletedATask(t *testing.T) {
	raw := &tg.Message{ID: 3, PeerID: &tg.PeerUser{UserID: 7}, Media: groceries()}
	users := []tg.UserClass{&tg.User{ID: 8, FirstName: "Bob", Username: "bob"}}
	chats := []tg.ChatClass{&tg.Channel{ID: 8, Title: "Team"}}

	bob, team := userRefTo(8), *channelRefTo(8)
	bob.Name, bob.Username, team.Name = "Bob", "bob", "Team"
	want := groceriesRead(bob, team)

	read, _ := extractMessages(
		&tg.MessagesMessages{Messages: []tg.MessageClass{raw}, Users: users, Chats: chats}, InputPeer{Type: PeerUser, ID: 7},
	)
	if !reflect.DeepEqual(read[0].Checklist, want) {
		t.Errorf("read checklist = %+v, want %+v", read[0].Checklist, want)
	}

	echo := messageFromUpdate(&tg.Updates{
		Updates: []tg.UpdateClass{&tg.UpdateNewMessage{Message: raw}}, Users: users, Chats: chats,
	}, InputPeer{Type: PeerUser, ID: 7}, 1, nil)
	if !reflect.DeepEqual(echo.Checklist, want) {
		t.Errorf("echoed checklist = %+v, want %+v", echo.Checklist, want)
	}
}

func TestConvertServiceMessage_ChecklistActions(t *testing.T) {
	checkServiceCases(t, map[string]serviceCase{
		"marked": {
			action: &tg.MessageActionTodoCompletions{Completed: []int{1, 4}, Incompleted: []int{5}},
			want: ServiceAction{
				Action: ServiceChecklistTasksMarked, CompletedTasks: []int{1, 4}, UncompletedTasks: []int{5},
			},
		},
		"added": {
			action: &tg.MessageActionTodoAppendTasks{List: groceries().Todo.List[1:]},
			want: ServiceAction{Action: ServiceChecklistTasksAdded, Tasks: []ChecklistTask{
				{ID: 4, Text: "Rye bread", Entities: []Entity{{Type: EntityTypeItalic, Length: 3}}},
				{ID: 5, Text: "Eggs"},
			}},
		},
	})
}
