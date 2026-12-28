package events

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/tgerr"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/lexfrei/mcp-tg/v2/internal/testutil"
	"github.com/lexfrei/mcp-tg/v2/internal/tools"
)

const (
	selfID   = 1
	friendID = 2
	chatID   = 77
	chatPeer = "-1000000000077"
	chatArgs = `{"peer":"@chat"}`
)

// scriptedClient serves one chat's history, newest first.
type scriptedClient struct {
	testutil.NoopClient

	peer       telegram.InputPeer
	history    []telegram.Message
	thread     map[int][]telegram.Message
	resolveErr error
	historyErr error
	noForward  bool // the forward read is not usable, so the newest page stands in
	resolves   int
	selfReads  int
}

func newScriptedClient(ids ...int) *scriptedClient {
	client := &scriptedClient{peer: telegram.InputPeer{Type: telegram.PeerChannel, ID: chatID, AccessHash: 9}}
	client.receive(friendID, ids...)

	return client
}

func (c *scriptedClient) ResolvePeer(context.Context, string) (telegram.InputPeer, error) {
	c.resolves++

	return c.peer, c.resolveErr
}

func (c *scriptedClient) GetSelf(context.Context) (*telegram.User, error) {
	c.selfReads++

	return &telegram.User{ID: selfID}, nil
}

func (c *scriptedClient) GetNewestPage(_ context.Context, _ telegram.InputPeer, topicID int) (telegram.NewestPage, error) {
	if c.historyErr != nil {
		return telegram.NewestPage{}, c.historyErr
	}

	raw := c.history
	if topicID != 0 {
		raw = c.thread[topicID]
	}

	page := telegram.NewestPage{HasMore: len(raw) >= telegram.DefaultLimit}
	raw = raw[:min(telegram.DefaultLimit, len(raw))]

	if len(raw) > 0 {
		page.Newest, page.Oldest = raw[0].ID, raw[len(raw)-1].ID
	}

	page.Messages = slices.Clone(raw)

	return page, nil
}

func (c *scriptedClient) GetPageAfter(
	ctx context.Context, peer telegram.InputPeer, topicID, after int,
) (telegram.PageAfter, error) {
	newest, err := c.GetNewestPage(ctx, peer, topicID)
	if err != nil || c.noForward {
		return telegram.PageAfter{
			Messages: newest.Messages, Oldest: newest.Oldest, Newest: newest.Newest,
			Truncated: newest.HasMore && newest.Oldest > after+1,
		}, err
	}

	raw := c.history
	if topicID != 0 {
		raw = c.thread[topicID]
	}

	above := slices.IndexFunc(raw, func(msg telegram.Message) bool { return msg.ID <= after })
	if above < 0 {
		above = len(raw)
	}

	raw = raw[max(0, above-telegram.PageAfterLimit):min(above+1, len(raw))]
	page := telegram.PageAfter{Messages: slices.Clone(raw), HasMore: above >= telegram.PageAfterLimit}

	if len(raw) > 0 {
		page.Newest, page.Oldest = raw[0].ID, raw[len(raw)-1].ID
	}

	return page, nil
}

func (c *scriptedClient) receive(from int64, ids ...int) {
	for _, id := range ids {
		c.history = append([]telegram.Message{{
			ID: id, FromID: from, FromType: telegram.PeerUser, FromName: "Ann", FromUsername: "ann",
			Date: int(time.Now().Unix()), Text: fmt.Sprintf("message %d", id),
		}}, c.history...)
	}
}

// join adds service messages, which take IDs like any other message.
func (c *scriptedClient) join(ids ...int) {
	c.receive(friendID, ids...)

	for idx := range ids {
		c.history[idx].Type = telegram.MessageTypeService
		c.history[idx].Service = &telegram.ServiceAction{Action: telegram.ServiceMemberJoined}
	}
}

func pollParams(cursor string) *PollParams {
	return &PollParams{Name: MessageReceived, Arguments: json.RawMessage(chatArgs), Cursor: &cursor}
}

func servicePollParams(cursor string) *PollParams {
	params := pollParams(cursor)
	params.Name = ServiceMessageReceived

	return params
}

func at(id int) string { return fmt.Sprintf("%s:%d", chatPeer, id) }

func mustPoll(t *testing.T, poll *poller, params *PollParams) *PollResult {
	t.Helper()

	result, err := poll.handle(context.Background(), nil, params)
	if err != nil {
		t.Fatalf("poll: %v", err)
	}

	if result.ResultType != "complete" || result.NextPollMs != nextPollMs || result.Events == nil || result.Cursor == "" {
		t.Errorf("incomplete result: %+v", result)
	}

	return result
}

func checkPoll(t *testing.T, got *PollResult, wantIDs []int, cursor int, truncated, hasMore bool) {
	t.Helper()

	ids := make([]int, 0, len(got.Events))
	for _, event := range got.Events {
		switch data := event.Data.(type) {
		case MessageData:
			ids = append(ids, data.MessageID)
		case ServiceMessageData:
			ids = append(ids, data.MessageID)
		default:
			t.Errorf("event %s carries %T", event.EventID, event.Data)
		}
	}

	if fmt.Sprint(ids) != fmt.Sprint(wantIDs) {
		t.Errorf("events = %v, want %v", ids, wantIDs)
	}

	if got.Cursor != at(cursor) {
		t.Errorf("cursor = %q, want %q", got.Cursor, at(cursor))
	}

	if got.Truncated != truncated || got.HasMore != hasMore {
		t.Errorf("truncated, hasMore = %v, %v; want %v, %v", got.Truncated, got.HasMore, truncated, hasMore)
	}
}

func messageData(t *testing.T, event Occurrence) MessageData {
	t.Helper()

	data, ok := event.Data.(MessageData)
	if !ok {
		t.Fatalf("event %s carries %T, want MessageData", event.EventID, event.Data)
	}

	return data
}

func TestPoll_NullCursorStartsFromNow(t *testing.T) {
	params := pollParams("")
	params.Cursor = nil
	params.MaxAgeMs = new(int64)

	checkPoll(t, mustPoll(t, newPoller(newScriptedClient(10, 11)), params), nil, 11, false, false)
}

func TestPoll_ReturnsNewMessagesOldestFirst(t *testing.T) {
	poll := newPoller(newScriptedClient(10, 11, 12))

	checkPoll(t, mustPoll(t, poll, pollParams(at(10))), []int{11, 12}, 12, false, false)
	checkPoll(t, mustPoll(t, poll, pollParams(at(12))), nil, 12, false, false)
}

func TestPoll_OwnMessagesAdvanceTheCursorOnly(t *testing.T) {
	client := newScriptedClient(10, 11)
	client.receive(selfID, 12)

	checkPoll(t, mustPoll(t, newPoller(client), pollParams(at(10))), []int{11}, 12, false, false)
}

// Telegram marks what the account sent, whoever the message is credited to.
func TestPoll_OutgoingMarkMakesAMessageOwn(t *testing.T) {
	client := newScriptedClient(10, 11, 12, 13)
	noSender, asChannel := &client.history[2], &client.history[1]
	noSender.Out, noSender.FromID = true, 0
	asChannel.Out, asChannel.FromID, asChannel.FromType = true, 500, telegram.PeerChannel

	checkPoll(t, mustPoll(t, newPoller(client), pollParams(at(10))), []int{13}, 13, false, false)
}

// A cursor above everything visible is what deleting the newest message
// leaves behind, and must not move back.
func TestPoll_CursorNeverMovesBack(t *testing.T) {
	checkPoll(t, mustPoll(t, newPoller(newScriptedClient(10)), pollParams(at(15))), nil, 15, false, false)
}

func TestPoll_MaxEventsDrainsInBatches(t *testing.T) {
	poll := newPoller(newScriptedClient(10, 11, 12, 13))
	two := 2

	params := pollParams(at(10))
	params.MaxEvents = &two
	checkPoll(t, mustPoll(t, poll, params), []int{11, 12}, 12, false, true)

	params = pollParams(at(12))
	params.MaxEvents = &two
	checkPoll(t, mustPoll(t, poll, params), []int{13}, 13, false, false)
}

// intRange lists the IDs from first to last.
func intRange(first, last int) []int {
	ids := make([]int, 0, last-first+1)
	for id := first; id <= last; id++ {
		ids = append(ids, id)
	}

	return ids
}

func TestPoll_DrainsMoreThanAPage(t *testing.T) {
	const page = telegram.PageAfterLimit

	last := 10 + page + 5
	poll := newPoller(newScriptedClient(intRange(10, last)...))

	checkPoll(t, mustPoll(t, poll, pollParams(at(10))), intRange(11, 10+page), 10+page, false, true)
	checkPoll(t, mustPoll(t, poll, pollParams(at(10+page))), intRange(11+page, last), last, false, false)
}

func TestPoll_MaxEventsDrainsABacklogOfSeveralPages(t *testing.T) {
	batch, last := 60, 10+2*telegram.PageAfterLimit
	poll := newPoller(newScriptedClient(intRange(10, last)...))
	cursor := 10

	for cursor < last {
		params := pollParams(at(cursor))
		params.MaxEvents = &batch
		next := min(cursor+batch, last)

		checkPoll(t, mustPoll(t, poll, params), intRange(cursor+1, next), next, false, next < last)
		cursor = next
	}
}

// Message IDs of a private chat have gaps, and one above the cursor is not a
// skipped message.
func TestPoll_GapAboveTheCursorIsNotTruncated(t *testing.T) {
	const page = telegram.PageAfterLimit

	poll := newPoller(newScriptedClient(append([]int{10}, intRange(501, 501+page)...)...))

	checkPoll(t, mustPoll(t, poll, pollParams(at(10))), intRange(501, 500+page), 500+page, false, true)
	checkPoll(t, mustPoll(t, poll, pollParams(at(500+page))), []int{501 + page}, 501+page, false, false)
}

// Joins are not events of this type, so a page of them has none to return, but what
// follows them must still be reached.
func TestPoll_PageOfServiceMessagesIsReadPast(t *testing.T) {
	const page = telegram.PageAfterLimit

	client := newScriptedClient(10)
	for _, id := range intRange(11, 10+page) {
		client.join(id)
	}

	client.receive(friendID, 11+page)
	poll := newPoller(client)

	checkPoll(t, mustPoll(t, poll, pollParams(at(10))), nil, 10+page, false, true)
	checkPoll(t, mustPoll(t, poll, pollParams(at(10+page))), []int{11 + page}, 11+page, false, false)
}

func TestPoll_MoreThanAPageIsTruncatedWithoutAForwardRead(t *testing.T) {
	client := newScriptedClient()
	client.noForward = true
	want := make([]int, 0, telegram.DefaultLimit)

	for id := range telegram.DefaultLimit + 5 {
		client.receive(friendID, id+11)

		if id >= 5 {
			want = append(want, id+11)
		}
	}

	checkPoll(t, mustPoll(t, newPoller(client), pollParams(at(10))), want, want[len(want)-1], true, false)
}

// Without a forward read a run of joins can push an unread message off the page and leave nothing on
// it to return. The skip must be reported, and only once.
func TestPoll_FullPageOfServiceMessagesIsTruncatedOnce(t *testing.T) {
	client := newScriptedClient(10, 11)
	client.noForward = true
	last := 11 + telegram.DefaultLimit

	for id := 12; id <= last; id++ {
		client.join(id)
	}

	poll := newPoller(client)

	checkPoll(t, mustPoll(t, poll, pollParams(at(10))), nil, last, true, false)
	checkPoll(t, mustPoll(t, poll, pollParams(at(last))), nil, last, false, false)
}

// Both types walk the same history, each past what the other one reports.
func TestPoll_EachTypeReturnsItsOwnKind(t *testing.T) {
	client := newScriptedClient(10, 11)
	client.join(12)
	client.receive(friendID, 13)

	poll := newPoller(client)

	checkPoll(t, mustPoll(t, poll, pollParams(at(10))), []int{11, 13}, 13, false, false)
	checkPoll(t, mustPoll(t, poll, servicePollParams(at(10))), []int{12}, 13, false, false)
	checkPoll(t, mustPoll(t, poll, servicePollParams(at(13))), nil, 13, false, false)
}

// A page with nothing of the polled type is not the end: the poll reports no
// events, and the client has to come back for the join above it.
func TestPoll_ServiceEventBeyondAPageOfOrdinaryMessages(t *testing.T) {
	client := newScriptedClient(10)
	last := 10 + telegram.PageAfterLimit
	client.receive(friendID, intRange(11, last)...)
	client.join(last + 1)

	poll := newPoller(client)

	checkPoll(t, mustPoll(t, poll, servicePollParams(at(10))), nil, last, false, true)
	checkPoll(t, mustPoll(t, poll, servicePollParams(at(last))), []int{last + 1}, last+1, false, false)
}

func TestPoll_EveryServiceActionIsAnEvent(t *testing.T) {
	client := newScriptedClient(10)
	want := make([]int, 0, len(telegram.ServiceActions()))

	for idx, action := range telegram.ServiceActions() {
		client.join(11 + idx)
		client.history[0].Service.Action = action
		want = append(want, 11+idx)
	}

	checkPoll(t, mustPoll(t, newPoller(client), servicePollParams(at(10))), want, want[len(want)-1], false, false)
}

func TestPoll_OwnServiceActionsAdvanceTheCursorOnly(t *testing.T) {
	client := newScriptedClient(10)
	client.join(11, 12, 13)
	client.history[0].FromID = selfID
	client.history[1].Out, client.history[1].FromID, client.history[1].FromType = true, chatID, telegram.PeerChannel

	checkPoll(t, mustPoll(t, newPoller(client), servicePollParams(at(10))), []int{11}, 13, false, false)
}

func TestPoll_ServiceEventShape(t *testing.T) {
	client := newScriptedClient(10)
	client.join(11)
	client.history[0].Date = 1700000000
	client.history[0].TopicID = 5
	client.history[0].Service = &telegram.ServiceAction{
		Action: telegram.ServiceMembersAdded,
		Users: []telegram.PeerRef{
			{Peer: telegram.InputPeer{Type: telegram.PeerUser, ID: 5, AccessHash: 99}, Name: "Bob", Username: "bob"},
			{Peer: telegram.InputPeer{Type: telegram.PeerChannel, ID: 6}},
		},
	}

	event := mustPoll(t, newPoller(client), servicePollParams(at(10))).Events[0]

	want := Occurrence{
		EventID: at(11), Name: ServiceMessageReceived, Timestamp: "2023-11-14T22:13:20Z",
		Data: ServiceMessageData{
			MessageID: 11, Peer: chatPeer, TopicID: 5, Action: "members_added",
			From: &tools.ParticipantItem{ID: friendID, Type: "user", Name: "Ann", Username: "ann"},
			Users: []tools.PeerRefItem{
				{ID: 5, Type: "user", Name: "Bob", Username: "bob"}, {ID: 6, Type: "channel"},
			},
		},
	}
	if !reflect.DeepEqual(event, want) {
		t.Errorf("event = %+v, want %+v", onTheWire(t, event), onTheWire(t, want))
	}
}

func TestPoll_NowCountsAServiceMessage(t *testing.T) {
	client := newScriptedClient(10)
	client.join(11)

	params := pollParams("")
	params.Cursor = nil

	checkPoll(t, mustPoll(t, newPoller(client), params), nil, 11, false, false)
}

func TestPoll_UnusableCursorResetsToNow(t *testing.T) {
	for _, cursor := range []string{"", "garbage", "11", "-1000000000078:10", chatPeer + ":", chatPeer + ":-4", chatPeer + ":1x"} {
		t.Run(cursor, func(t *testing.T) {
			checkPoll(t, mustPoll(t, newPoller(newScriptedClient(10, 11)), pollParams(cursor)), nil, 11, true, false)
		})
	}
}

func TestPoll_MaxAgeDropsOldMessages(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := newScriptedClient(10, 11)

		time.Sleep(time.Hour)
		client.receive(friendID, 12)

		minute := time.Minute.Milliseconds()
		params := pollParams(at(10))
		params.MaxAgeMs = &minute
		checkPoll(t, mustPoll(t, newPoller(client), params), []int{12}, 12, true, false)

		params = pollParams(at(11))
		params.MaxAgeMs = &minute
		checkPoll(t, mustPoll(t, newPoller(client), params), []int{12}, 12, false, false)
	})
}

func TestPoll_TopicReadsTheThread(t *testing.T) {
	client := newScriptedClient(10, 11, 12)
	client.thread = map[int][]telegram.Message{5: {client.history[0]}}

	params := pollParams(at(10))
	params.Arguments = json.RawMessage(`{"peer":"@chat","topicId":5}`)

	checkPoll(t, mustPoll(t, newPoller(client), params), []int{12}, 12, false, false)
}

// The comments under a channel post live in its discussion group and carry
// that group's message IDs, which mean another message in the channel.
func TestPoll_CommentNamesItsOwnChat(t *testing.T) {
	client := newScriptedClient(10, 11)
	client.history[0].PeerID = telegram.InputPeer{Type: telegram.PeerChannel, ID: chatID + 1}
	client.thread = map[int][]telegram.Message{5: {client.history[0]}}

	params := pollParams(at(10))
	params.Arguments = json.RawMessage(`{"peer":"@chat","topicId":5}`)

	result := mustPoll(t, newPoller(client), params)
	checkPoll(t, result, []int{11}, 11, false, false)

	const group = "-1000000000078"
	if event := result.Events[0]; messageData(t, event).Peer != group || event.EventID != group+":11" {
		t.Errorf("event = %+v, want peer and eventId to name %s", event, group)
	}
}

func TestPoll_EventShape(t *testing.T) {
	client := newScriptedClient(10, 11)
	client.history[0].Date = 1700000000
	client.history[0].TopicID = 5
	client.history[0].Text = strings.Repeat("ж", textLimit+1)

	event := mustPoll(t, newPoller(client), pollParams(at(10))).Events[0]

	if event.EventID != at(11) || event.Name != MessageReceived || event.Timestamp != "2023-11-14T22:13:20Z" {
		t.Errorf("unexpected envelope: %+v", event)
	}

	data := messageData(t, event)
	if data.Peer != chatPeer || data.TopicID != 5 || data.Type != "text" || data.From == nil {
		t.Fatalf("unexpected data: %+v", data)
	}

	if data.From.ID != friendID || data.From.Type != "user" || data.From.Name != "Ann" || data.From.Username != "ann" {
		t.Errorf("unexpected sender: %+v", data.From)
	}

	if got := utf8.RuneCountInString(strings.TrimSuffix(data.Text, "…")); got != textLimit {
		t.Errorf("text has %d runes, want %d", got, textLimit)
	}
}

func TestPoll_ChecklistEventShape(t *testing.T) {
	bob := telegram.PeerRef{Peer: telegram.InputPeer{Type: telegram.PeerUser, ID: 5, AccessHash: 99}, Name: "Bob"}
	bold := []telegram.Entity{{Type: telegram.EntityTypeBold, Length: 4}}

	client := newScriptedClient(10, 11)
	client.history[0].Type = telegram.MessageTypeChecklist
	client.history[0].Checklist = &telegram.Checklist{
		Title: "List", TitleEntities: bold, OthersCanAppend: true,
		Tasks: []telegram.ChecklistTask{{ID: 1, Text: "Milk", Entities: bold, CompletedBy: &bob, CompletedAt: 1700000000}, {ID: 2}},
	}

	data := messageData(t, mustPoll(t, newPoller(client), pollParams(at(10))).Events[0])

	want := &ChecklistData{
		Title: "List", TitleEntities: bold, OthersCanAppend: true,
		Tasks: []ChecklistTaskData{
			{
				ID: 1, Text: "Milk", Entities: bold, CompletedAt: 1700000000,
				CompletedBy: &tools.PeerRefItem{ID: 5, Type: "user", Name: "Bob"},
			},
			{ID: 2},
		},
	}
	if data.Type != "checklist" || !reflect.DeepEqual(data.Checklist, want) {
		t.Errorf("type %q, checklist %+v, want %+v", data.Type, data.Checklist, want)
	}
}

func TestPoll_NoSenderIsOmitted(t *testing.T) {
	client := newScriptedClient(10, 11)
	client.history[0].FromID = 0

	if from := messageData(t, mustPoll(t, newPoller(client), pollParams(at(10))).Events[0]).From; from != nil {
		t.Errorf("a message without a sender carries from = %+v", from)
	}
}

// Resolving a username and reading the account are requests of their own; at
// the advertised polling rate either one per poll would draw a FLOOD_WAIT.
func TestPoll_ReusesPeerAndSelf(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := newScriptedClient(10)
		poll := newPoller(client)

		for range 3 {
			mustPoll(t, poll, pollParams(at(10)))
		}

		if client.resolves != 1 || client.selfReads != 1 {
			t.Errorf("3 polls made %d resolves and %d self reads, want 1 and 1", client.resolves, client.selfReads)
		}

		time.Sleep(peerTTL + time.Second)

		client.peer.ID++ // the username moved to another chat
		result := mustPoll(t, poll, pollParams(at(10)))

		if client.resolves != 2 || !result.Truncated {
			t.Errorf("after the TTL: %d resolves, truncated %v; want 2, true", client.resolves, result.Truncated)
		}
	})
}

func TestPoll_ReusesABasicGroup(t *testing.T) {
	client := newScriptedClient(10)
	client.peer = telegram.InputPeer{Type: telegram.PeerChat, ID: chatID}
	poll := newPoller(client)

	for range 3 {
		mustPoll(t, poll, pollParams("-77:10"))
	}

	if client.resolves != 1 {
		t.Errorf("3 polls made %d resolves, want 1", client.resolves)
	}
}

func TestPoll_FailedLookupsAreNotKept(t *testing.T) {
	tests := map[string]func(*scriptedClient){
		"error":          func(c *scriptedClient) { c.resolveErr = tgerr.New(400, "USERNAME_NOT_OCCUPIED") },
		"cancellation":   func(c *scriptedClient) { c.resolveErr = context.Canceled },
		"no access hash": func(c *scriptedClient) { c.peer.AccessHash = 0 },
	}

	for name, breakLookup := range tests {
		t.Run(name, func(t *testing.T) {
			client := newScriptedClient(10)
			working := client.peer
			poll := newPoller(client)

			breakLookup(client)

			_, _ = poll.handle(context.Background(), nil, pollParams(at(10)))

			client.peer, client.resolveErr = working, nil
			mustPoll(t, poll, pollParams(at(10)))

			if client.resolves != 2 {
				t.Errorf("%d resolves, want the second poll to look the peer up again", client.resolves)
			}
		})
	}
}

func TestPoll_KeptPeersAreBounded(t *testing.T) {
	poll := newPoller(newScriptedClient(10))

	for id := range peersLimit + 10 {
		params := pollParams(at(10))
		params.Arguments = json.RawMessage(fmt.Sprintf(`{"peer":"@chat%d"}`, id))
		mustPoll(t, poll, params)
	}

	if len(poll.peers) != peersLimit {
		t.Errorf("%d peers kept, want %d", len(poll.peers), peersLimit)
	}

	newest := fmt.Sprintf("@chat%d", peersLimit+9)
	if _, kept := poll.peers[newest]; !kept {
		t.Error("the peer just resolved was evicted")
	}
}

// chatDirectory resolves two usernames to two chats, as a client that the
// allowlist can wrap.
type chatDirectory struct {
	*scriptedClient
}

func (chatDirectory) ResolvePeer(_ context.Context, identifier string) (telegram.InputPeer, error) {
	peer := telegram.InputPeer{Type: telegram.PeerChannel, ID: chatID, AccessHash: 9}
	if identifier != "@chat" {
		peer.ID++
	}

	return peer, nil
}

func (chatDirectory) GetDialogsPage(context.Context, telegram.DialogOpts) (telegram.DialogPage, error) {
	return telegram.DialogPage{}, nil
}

func TestPoll_AllowlistScopesThePeer(t *testing.T) {
	client := telegram.NewPeerAllowlist(chatDirectory{newScriptedClient(10, 11)}, []string{"@chat"})
	poll := newPoller(client)

	checkPoll(t, mustPoll(t, poll, pollParams(at(10))), []int{11}, 11, false, false)

	params := pollParams(at(10))
	params.Arguments = json.RawMessage(`{"peer":"@other"}`)

	for range 2 {
		_, err := poll.handle(context.Background(), nil, params)
		checkCode(t, err, codeForbidden)
	}
}

func TestPoll_InvalidParams(t *testing.T) {
	negative, zero := int64(-1), 0

	tests := map[string]*PollParams{
		"no arguments":       {Name: MessageReceived},
		"null arguments":     {Name: MessageReceived, Arguments: json.RawMessage(`null`)},
		"array arguments":    {Name: MessageReceived, Arguments: json.RawMessage(`[]`)},
		"no peer":            {Name: MessageReceived, Arguments: json.RawMessage(`{}`)},
		"numeric peer":       {Name: MessageReceived, Arguments: json.RawMessage(`{"peer":5}`)},
		"unknown argument":   {Name: MessageReceived, Arguments: json.RawMessage(`{"peer":"@chat","from":"@ann"}`)},
		"zero topic":         {Name: MessageReceived, Arguments: json.RawMessage(`{"peer":"@chat","topicId":0}`)},
		"topic above int32":  {Name: MessageReceived, Arguments: json.RawMessage(`{"peer":"@chat","topicId":4294967297}`)},
		"negative maxAgeMs":  {Name: MessageReceived, Arguments: json.RawMessage(chatArgs), MaxAgeMs: &negative},
		"maxEvents of zero":  {Name: MessageReceived, Arguments: json.RawMessage(chatArgs), MaxEvents: &zero},
		"no params whatever": nil,
	}

	for name, params := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := newPoller(newScriptedClient(10)).handle(context.Background(), nil, params)
			checkCode(t, err, jsonrpc.CodeInvalidParams)
		})
	}
}

func checkCode(t *testing.T, err error, want int64) *jsonrpc.Error {
	t.Helper()

	var wire *jsonrpc.Error
	if !errors.As(err, &wire) {
		t.Fatalf("got %v, want a JSON-RPC error %d", err, want)
	}

	if wire.Code != want {
		t.Errorf("code = %d (%s), want %d", wire.Code, wire.Message, want)
	}

	return wire
}

func TestPoll_UnknownEventIsNotFound(t *testing.T) {
	_, err := newPoller(newScriptedClient()).handle(context.Background(), nil, &PollParams{Name: "message.sent"})

	wire := checkCode(t, err, codeNotFound)
	if string(wire.Data) != `{"kind":"event"}` {
		t.Errorf("data = %s", wire.Data)
	}
}

func TestPoll_TelegramFailures(t *testing.T) {
	tests := map[string]struct {
		resolve, history error
		want             int64
	}{
		"peer not on the allowlist": {resolve: telegram.ErrPeerNotAllowed, want: codeForbidden},
		"invite not joined":         {resolve: telegram.ErrInviteNotJoined, want: codeForbidden},
		"access lost":               {history: tgerr.New(400, "CHANNEL_PRIVATE"), want: codeForbidden},
		"forbidden chat":            {history: tgerr.New(403, "CHAT_FORBIDDEN"), want: codeForbidden},
		"broken allowlist entry": {
			resolve: errors.Mark(tgerr.New(400, "USERNAME_NOT_OCCUPIED"), telegram.ErrAllowlistEntry), want: jsonrpc.CodeInternalError,
		},
		"no such username":    {resolve: tgerr.New(400, "USERNAME_NOT_OCCUPIED"), want: jsonrpc.CodeInvalidParams},
		"empty peer":          {resolve: telegram.ErrEmptyPeer, want: jsonrpc.CodeInvalidParams},
		"peer record missing": {resolve: telegram.ErrPeerNotFound, want: jsonrpc.CodeInvalidParams},
		"no such thread":      {history: tgerr.New(400, "MSG_ID_INVALID"), want: jsonrpc.CodeInvalidParams},
		"thread elsewhere":    {history: telegram.ErrMessageNotInChat, want: jsonrpc.CodeInvalidParams},
		"flood wait":          {history: tgerr.New(420, "FLOOD_WAIT_90"), want: jsonrpc.CodeInternalError},
		"telegram is down":    {history: tgerr.New(500, "RPC_CALL_FAIL"), want: jsonrpc.CodeInternalError},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			client := newScriptedClient(10)
			client.resolveErr, client.historyErr = tt.resolve, tt.history

			for _, cursor := range []*string{nil, new(at(10))} {
				params := pollParams("")
				params.Cursor = cursor

				_, err := newPoller(client).handle(context.Background(), nil, params)
				wire := checkCode(t, err, tt.want)

				if name == "flood wait" && !strings.Contains(wire.Message, "retry after 90s") {
					t.Errorf("message = %q, want the retry delay", wire.Message)
				}
			}
		})
	}
}

func TestPoll_PeerResolvedToNothing(t *testing.T) {
	_, err := newPoller(&scriptedClient{}).handle(context.Background(), nil, pollParams(at(10)))
	checkCode(t, err, jsonrpc.CodeInvalidParams)
}

// A numeric user without an access hash is a lookup that may succeed later, so
// a watch that has begun waits for it where it stands: an error could end it.
func TestPoll_UnresolvedUserKeepsAStartedWatch(t *testing.T) {
	client := newScriptedClient(10)
	client.peer = telegram.InputPeer{Type: telegram.PeerUser, ID: friendID}
	poll := newPoller(client)
	cursor := "2:9"

	result, err := poll.handle(context.Background(), nil, pollParams(cursor))
	if err != nil {
		t.Fatalf("unresolved: %v", err)
	}

	if len(result.Events) != 0 || result.Cursor != cursor || result.Truncated || result.HasMore || result.NextPollMs != unresolvedPollMs {
		t.Errorf("unresolved: %+v, want no events, the same cursor and a later poll", result)
	}

	client.peer.AccessHash = 9

	for _, want := range []int{1, 0} {
		result, err = poll.handle(context.Background(), nil, pollParams(cursor))
		if err != nil || len(result.Events) != want || result.Cursor != "2:10" || result.NextPollMs != nextPollMs {
			t.Fatalf("resolved: %+v, %v; want %d events", result, err, want)
		}

		cursor = result.Cursor
	}
}

// Without a cursor there is no watch to keep, and whoever starts one has to
// learn that it sees nothing.
func TestPoll_UnresolvedUserFailsTheFirstPoll(t *testing.T) {
	client := &scriptedClient{peer: telegram.InputPeer{Type: telegram.PeerUser, ID: friendID}}
	params := pollParams("")
	params.Cursor = nil

	_, err := newPoller(client).handle(context.Background(), nil, params)

	wire := checkCode(t, err, jsonrpc.CodeInternalError)
	if !strings.Contains(wire.Message, tools.UnresolvedUserHint) {
		t.Errorf("message = %q, want it to say when a numeric user ID works", wire.Message)
	}
}
