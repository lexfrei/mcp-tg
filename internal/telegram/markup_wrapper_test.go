package telegram

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
)

// textInvoker accepts every request that carries a text, and answers a dialog
// scan with no dialogs.
type textInvoker struct {
	uploads  int
	scans    int
	text     string
	entities []tg.MessageEntityClass
	dialogs  tg.MessagesDialogs
}

func (i *textInvoker) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	switch req := input.(type) {
	case *tg.MessagesGetDialogsRequest:
		i.scans++

		return encodeAndDecode(&i.dialogs, output)
	case *tg.MessagesGetMessagesRequest:
		return encodeAndDecode(&tg.MessagesMessages{}, output)
	case *tg.UploadSaveFilePartRequest:
		i.uploads++

		return encodeResp(&tg.BoolTrue{}, output)
	case *tg.MessagesUploadMediaRequest:
		return encodeResp(uploadMediaResponse(req.Media), output)
	case *tg.MessagesSaveDraftRequest:
		i.text, i.entities = req.Message, req.Entities

		return encodeResp(&tg.BoolTrue{}, output)
	case *tg.MessagesSendMessageRequest:
		i.text, i.entities = req.Message, req.Entities
	case *tg.MessagesEditMessageRequest:
		i.text, i.entities = req.Message, req.Entities
	case *tg.MessagesSendMediaRequest:
		i.text, i.entities = req.Message, req.Entities
	case *tg.MessagesSendMultiMediaRequest:
		i.text, i.entities = req.MultiMedia[0].Message, req.MultiMedia[0].Entities
	default:
		return errUnexpectedRequest
	}

	return encodeResp(&tg.Updates{}, output)
}

// textWrites calls every wrapper method that takes a parse mode, checklists
// aside.
func textWrites(t *testing.T) map[string]func(client Client, text, mode string) error {
	t.Helper()

	ctx, peer, file := t.Context(), InputPeer{Type: PeerUser, ID: 1, AccessHash: 2}, writeTempFile(t, "a.txt", 5)

	//nolint:wrapcheck // The tests look at the error as it comes.
	return map[string]func(client Client, text, mode string) error{
		"send": func(client Client, text, mode string) error {
			_, err := client.SendMessage(ctx, peer, text, SendOpts{ParseMode: mode})

			return err
		},
		"edit": func(client Client, text, mode string) error {
			_, err := client.EditMessage(ctx, peer, 3, text, mode, true)

			return err
		},
		"file": func(client Client, text, mode string) error {
			_, err := client.SendFile(ctx, peer, file, text, SendOpts{ParseMode: mode})

			return err
		},
		"album": func(client Client, text, mode string) error {
			_, err := client.SendAlbum(ctx, peer, []string{file, file}, text, SendOpts{ParseMode: mode})

			return err
		},
		"draft": func(client Client, text, mode string) error {
			return client.SetDraft(ctx, peer, text, mode, 0)
		},
	}
}

func newTextWrapper(inv tg.Invoker) *Wrapper {
	api := tg.NewClient(inv)

	return &Wrapper{api: api, up: uploader.NewUploader(api), cache: NewPeerCache()}
}

func TestParseModes_ReachEveryRequestWithText(t *testing.T) {
	t.Parallel()

	const (
		plain    = "a 🙂 b, c"
		mentions = 5
	)

	sources := map[string]string{
		ParseModeHTML:       `a <b>🙂</b> <a href="tg://user?id=5">b</a>, <a href="tg://user?id=5">c</a>`,
		ParseModeMarkdownV2: "a *🙂* [b](tg://user?id=5), [c](tg://user?id=5)",
	}

	mention := func(offset int) tg.MessageEntityClass {
		return &tg.InputMessageEntityMentionName{Offset: offset, Length: 1, UserID: &tg.InputUser{UserID: mentions, AccessHash: 77}}
	}
	want := []tg.MessageEntityClass{&tg.MessageEntityBold{Offset: 2, Length: 2}, mention(5), mention(8)}

	for name, write := range textWrites(t) {
		for mode, source := range sources {
			inv := &textInvoker{}
			wrap := newTextWrapper(inv)
			wrap.cache.Store(InputPeer{Type: PeerUser, ID: mentions, AccessHash: 77})

			err := write(wrap, source, mode)
			if err != nil {
				t.Errorf("%s in %s: %v", name, mode, err)

				continue
			}

			if inv.text != plain {
				t.Errorf("%s in %s: text = %q, want %q", name, mode, inv.text, plain)
			}

			if !slices.EqualFunc(inv.entities, want, func(a, b tg.MessageEntityClass) bool { return a.String() == b.String() }) {
				t.Errorf("%s in %s: entities = %v, want %v", name, mode, inv.entities, want)
			}
		}
	}
}

// Telegram does not say what it does with a mention it cannot place, so the
// text is refused while nothing has been sent or uploaded.
func TestParseModes_RefuseAMentionOfAnUnknownUser(t *testing.T) {
	t.Parallel()

	for name, write := range textWrites(t) {
		inv := &textInvoker{}

		err := write(newTextWrapper(inv), "[b](tg://user?id=5)", ParseModeMarkdownV2)
		if !errors.Is(err, ErrMentionUnresolved) || !strings.Contains(err.Error(), "id=5") {
			t.Errorf("%s: err = %v, want ErrMentionUnresolved with the ID", name, err)
		}

		if inv.text != "" || inv.uploads != 0 || inv.scans == 0 {
			t.Errorf("%s: sent %q after %d uploads and %d dialog scans; want nothing sent and the dialogs searched",
				name, inv.text, inv.uploads, inv.scans)
		}
	}
}

func TestParseModes_SeveralMentionsOfOneUserCostOneLookup(t *testing.T) {
	t.Parallel()

	const (
		userID  = 5
		mention = "[a](tg://user?id=5)"
	)

	scans := map[int]int{}

	for _, mentions := range []int{1, 3} {
		inv := &textInvoker{dialogs: tg.MessagesDialogs{
			Dialogs: []tg.DialogClass{&tg.Dialog{Peer: &tg.PeerUser{UserID: userID}}},
			Users:   []tg.UserClass{&tg.User{ID: userID, AccessHash: 77}},
		}}

		err := newTextWrapper(inv).SetDraft(t.Context(), InputPeer{Type: PeerUser, ID: 1, AccessHash: 2},
			strings.Repeat(mention, mentions), ParseModeMarkdownV2, 0)
		if err != nil || len(inv.entities) != mentions {
			t.Fatalf("%d mentions: %v, sent %v", mentions, err, inv.entities)
		}

		scans[mentions] = inv.scans
	}

	if scans[1] == 0 || scans[3] != scans[1] {
		t.Errorf("one mention took %d requests, three took %d; want the same", scans[1], scans[3])
	}
}

func TestParseModes_RefuseMalformedTextBeforeAnyRequest(t *testing.T) {
	t.Parallel()

	for name, write := range textWrites(t) {
		for mode, source := range map[string]string{ParseModeHTML: "<b>a", ParseModeMarkdownV2: "a."} {
			inv := &textInvoker{}

			err := write(newTextWrapper(inv), source, mode)

			var markup *MarkupError
			if !errors.As(err, &markup) || inv.text != "" || inv.uploads != 0 {
				t.Errorf("%s in %s: err = %v after %d uploads, sent %q; want a MarkupError and no request",
					name, mode, err, inv.uploads, inv.text)
			}
		}
	}
}

func TestPeerAllowlist_RefusesAMentionOfAnUnlistedUser(t *testing.T) {
	t.Parallel()

	for name, write := range textWrites(t) {
		inv := &textInvoker{}
		wrap := newTextWrapper(inv)
		wrap.cache.StoreAll([]InputPeer{{Type: PeerUser, ID: 5, AccessHash: 77}, {Type: PeerUser, ID: 6, AccessHash: 78}})

		list := NewPeerAllowlist(wrap, []string{"6"})

		for _, source := range []struct{ mode, text string }{
			{ParseModeHTML, `<a href="tg://user?id=5">a</a>`},
			{ParseModeMarkdownV2, "[a](tg://user?id=6) [a](tg://user?id=5)"},
		} {
			err := write(list, source.text, source.mode)
			if !errors.Is(err, ErrPeerNotAllowed) || inv.text != "" || inv.uploads != 0 {
				t.Errorf("%s in %s: err = %v after %d uploads, sent %q; want ErrPeerNotAllowed and no request",
					name, source.mode, err, inv.uploads, inv.text)
			}
		}

		err := write(list, "[a](tg://user?id=6)", ParseModeMarkdownV2)
		if err != nil || inv.text != "a" {
			t.Errorf("%s: a listed mention: err = %v, sent %q", name, err, inv.text)
		}
	}
}

func TestChecklists_TakeTheBotAPIModes(t *testing.T) {
	t.Parallel()

	const date = 1647531900

	for mode, source := range map[string]string{
		ParseModeHTML:       `<b>a</b> <tg-time unix="1647531900">b</tg-time>`,
		ParseModeMarkdownV2: "*a* ![b](tg://time?unix=1647531900)",
	} {
		text, err := checklistText(source, mode)
		if err != nil || text.Text != "a b" || len(text.Entities) != 2 {
			t.Fatalf("%s: %+v, %v", mode, text, err)
		}

		if when, ok := text.Entities[1].(*tg.MessageEntityFormattedDate); !ok || when.Date != date {
			t.Errorf("%s: second entity = %v, want the date", mode, text.Entities[1])
		}
	}

	for _, tc := range []struct{ mode, source string }{
		{ParseModeHTML, "<code>a</code>"},
		{ParseModeHTML, "<blockquote expandable>a</blockquote>"},
		{ParseModeMarkdownV2, "[a](tg://user?id=5)"},
		{ParseModeMarkdownV2, "[a](example.com)"},
	} {
		_, err := checklistText(tc.source, tc.mode)
		if !errors.Is(err, ErrChecklistFormatting) {
			t.Errorf("%s %q: err = %v, want ErrChecklistFormatting", tc.mode, tc.source, err)
		}
	}

	_, err := checklistText("<b>a", ParseModeHTML)
	if err == nil {
		t.Error("a malformed text is accepted")
	}
}

func TestParseModes_EntitiesReadBack(t *testing.T) {
	t.Parallel()

	plain, entities, err := ParseText(`<tg-time unix="1647531900" format="wDT">a</tg-time><a href="tg://user?id=5">b</a>`, ParseModeHTML)
	if err != nil {
		t.Fatalf("%q: %v", plain, err)
	}

	got := ConvertEntities(entities)
	want := []Entity{
		{Type: EntityTypeDateTime, Length: 1, UnixTime: 1647531900, DateTimeFormat: "wDT"},
		{Type: EntityTypeMentionName, Offset: 1, Length: 1, UserID: 5},
	}

	if !slices.Equal(got, want) {
		t.Errorf("entities = %+v, want %+v", got, want)
	}
}
