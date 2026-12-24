package telegram

import (
	"testing"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
)

func contactsReply(mine, global []tg.PeerClass, users ...tg.UserClass) *scriptedInvoker {
	return &scriptedInvoker{reply: func(int, bin.Encoder) (bin.Encoder, error) {
		return &tg.ContactsFound{MyResults: mine, Results: global, Users: users}, nil
	}}
}

func testUser(id int64, contact bool) *tg.User {
	return &tg.User{ID: id, AccessHash: id * 10, Contact: contact}
}

func TestSearchContacts_KeepsOnlyContactsAndCachesThem(t *testing.T) {
	wrap := newWrapperWithInvoker(contactsReply(
		[]tg.PeerClass{&tg.PeerUser{UserID: 1}},
		[]tg.PeerClass{&tg.PeerUser{UserID: 2}},
		testUser(1, true), testUser(2, false),
	))

	page, err := wrap.SearchContacts(t.Context(), "q", 5)
	if err != nil {
		t.Fatalf("SearchContacts: %v", err)
	}

	if len(page.Users) != 1 || page.Users[0].ID != 1 || page.HasMore {
		t.Errorf("page = %+v, want only contact 1 and no more", page)
	}

	peer, err := wrap.ResolvePeer(t.Context(), "1")
	if err != nil || peer.AccessHash != 10 {
		t.Errorf("peer = %+v, %v, want the cached access hash", peer, err)
	}
}

func TestSearchContacts_LimitAndHasMore(t *testing.T) {
	two := []tg.PeerClass{&tg.PeerUser{UserID: 1}, &tg.PeerUser{UserID: 2}}
	users := []tg.UserClass{testUser(1, true), testUser(2, true)}
	long := []tg.PeerClass{&tg.PeerUser{UserID: 1}, &tg.PeerUser{UserID: 2}, &tg.PeerChat{ChatID: 3}}

	cases := []struct {
		name      string
		mine      []tg.PeerClass
		global    []tg.PeerClass
		limit     int
		wantSent  int
		wantCount int
		wantMore  bool
		found     []tg.UserClass
	}{
		{"omitted limit sends the default", two, nil, 0, 50, 2, false, nil},
		{"own list at the limit", two, nil, 2, 2, 2, true, nil},
		{"global list at the limit says nothing", nil, two, 2, 2, 2, false, nil},
		{"own list longer than the limit is complete", long, nil, 2, 2, 2, false, nil},
		{
			name: "contacts cut from a longer own list", mine: long, limit: 2, wantSent: 2, wantCount: 2, wantMore: true,
			found: []tg.UserClass{testUser(1, true), testUser(2, true), testUser(3, true)},
		},
		{"results are cut to the limit", two[:1], two[1:], 1, 1, 1, true, nil},
	}

	for _, tc := range cases {
		found := users
		if tc.found != nil {
			found = tc.found
		}

		invoker := contactsReply(tc.mine, tc.global, found...)
		reply := invoker.reply
		sent := 0
		invoker.reply = func(call int, input bin.Encoder) (bin.Encoder, error) {
			if req, ok := input.(*tg.ContactsSearchRequest); ok {
				sent = req.Limit
			}

			return reply(call, input)
		}

		page, err := newWrapperWithInvoker(invoker).SearchContacts(t.Context(), "q", tc.limit)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}

		if sent != tc.wantSent || len(page.Users) != tc.wantCount || page.HasMore != tc.wantMore {
			t.Errorf("%s: sent %d, got %d users, hasMore %v", tc.name, sent, len(page.Users), page.HasMore)
		}
	}
}
