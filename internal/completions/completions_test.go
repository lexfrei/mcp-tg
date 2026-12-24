package completions

import (
	"slices"
	"testing"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
)

func TestMatchDialogs_Username(t *testing.T) {
	dialogs := []telegram.Dialog{
		{Username: "durov", Title: "Pavel Durov"},
		{Username: "telegram", Title: "Telegram"},
	}

	values := matchDialogs(dialogs, "dur").Values
	if len(values) != 1 || values[0] != "@durov" {
		t.Errorf("matchDialogs('dur') = %v, want [@durov]", values)
	}
}

func TestMatchDialogs_Title(t *testing.T) {
	dialogs := []telegram.Dialog{
		{Title: "My User", Peer: telegram.InputPeer{Type: telegram.PeerUser, ID: 7}},
		{Title: "My Chat", Peer: telegram.InputPeer{Type: telegram.PeerChat, ID: 8}},
		{Title: "My Channel", Peer: telegram.InputPeer{Type: telegram.PeerChannel, ID: 9}},
		{Title: "My Named", Username: "other"},
	}

	got := matchDialogs(dialogs, "my ").Values
	if want := []string{"7", "-8", "-1000000000009", "@other"}; !slices.Equal(got, want) {
		t.Errorf("matchDialogs('my ') = %v, want %v", got, want)
	}
}

func TestMatchDialogs_CaseInsensitive(t *testing.T) {
	dialogs := []telegram.Dialog{
		{Username: "Durov"},
	}

	values := matchDialogs(dialogs, "DUR").Values
	if len(values) != 1 {
		t.Errorf("matchDialogs('DUR') = %v, want 1 match", values)
	}
}

func TestMatchDialogs_TypedAtSign(t *testing.T) {
	dialogs := []telegram.Dialog{
		{Username: "durov"},
		{Title: "Durable", Peer: telegram.InputPeer{Type: telegram.PeerChat, ID: 8}},
	}

	got := matchDialogs(dialogs, "@dur").Values
	if want := []string{"@durov", "-8"}; !slices.Equal(got, want) {
		t.Errorf("matchDialogs('@dur') = %v, want %v", got, want)
	}
}

func TestMatchDialogs_TitleStartingWithAtSign(t *testing.T) {
	dialogs := []telegram.Dialog{{Title: "@home team", Peer: telegram.InputPeer{Type: telegram.PeerChat, ID: 8}}}

	got := matchDialogs(dialogs, "@home").Values
	if want := []string{"-8"}; !slices.Equal(got, want) {
		t.Errorf("matchDialogs('@home') = %v, want %v", got, want)
	}
}

func TestMatchDialogs_Empty(t *testing.T) {
	values := matchDialogs(nil, "test").Values
	if len(values) != 0 {
		t.Errorf("matchDialogs(nil) = %v, want empty", values)
	}
}

func TestMatchDialogs_MaxCompletions(t *testing.T) {
	dialogs := make([]telegram.Dialog, 30)
	for idx := range dialogs {
		dialogs[idx] = telegram.Dialog{Username: "user"}
	}

	values := matchDialogs(dialogs, "u").Values
	if len(values) != maxCompletions {
		t.Errorf("matchDialogs returned %d, want max %d", len(values), maxCompletions)
	}
}

func TestMatchesPrefix(t *testing.T) {
	if !matchesPrefix("hello", "hel") {
		t.Error("matchesPrefix('hello', 'hel') = false")
	}

	if matchesPrefix("hello", "xyz") {
		t.Error("matchesPrefix('hello', 'xyz') = true")
	}

	if matchesPrefix("", "test") {
		t.Error("matchesPrefix('', 'test') = true")
	}
}
