package telegram

import (
	"slices"
	"testing"
	"time"
)

func mainDialogIDs(server *dialogServer) []int64 {
	var ids []int64

	for idx := range server.total {
		if !server.archivedAt(idx) {
			ids = append(ids, dialogUserID(idx))
		}
	}

	return ids
}

// The server was seen returning archived chats with the main list, so the
// listing goes by the folder each dialog names. A page the filter shortens or
// empties is not the end of the list.
func TestDialogPages_MainListLeavesTheArchiveOut(t *testing.T) {
	for name, server := range map[string]*dialogServer{
		"scattered":               {total: 350, perDate: 4, archivedAt: func(idx int) bool { return idx%4 == 1 }},
		"a whole page":            {total: 350, archivedAt: func(idx int) bool { return idx >= 100 && idx < 200 }},
		"the first page":          {total: 350, archivedAt: func(idx int) bool { return idx < 100 }},
		"the end":                 {total: 350, archivedAt: func(idx int) bool { return idx >= 90 }},
		"among pinned chats":      {total: 350, pinned: 3, archivedAt: func(idx int) bool { return idx == 1 || idx == 50 }},
		"among a page of pinned":  {total: 350, pinned: 120, archivedAt: func(idx int) bool { return idx%4 == 1 }},
		"everything but the last": {total: 350, archivedAt: func(idx int) bool { return idx < 349 }},
	} {
		want := mainDialogIDs(server)

		for _, limit := range []int{1, 60, 100, 1000} {
			if ids := walkDialogPages(t, newWrapperWithInvoker(server), limit); !slices.Equal(ids, want) {
				t.Errorf("%s, limit %d: ids = %v, want %v", name, limit, ids, want)
			}

			list := allowlistOverServer(server, "1001", "1050", "1349", "1100")
			wantAllowed := slices.DeleteFunc(slices.Clone(want), func(id int64) bool {
				return !slices.Contains([]int64{1001, 1050, 1100, 1349}, id)
			})

			if ids := walkDialogPages(t, list, limit); !slices.Equal(ids, wantAllowed) {
				t.Errorf("%s, limit %d: allowed ids = %v, want %v", name, limit, ids, wantAllowed)
			}
		}
	}
}

// An archive longer than one call reads must not hide the main chats behind
// it: the call that stops inside it says so and can be continued.
func TestDialogPages_MainListGoesOnPastTheScanBound(t *testing.T) {
	server := &dialogServer{total: 5300, archivedAt: func(idx int) bool { return idx >= 10 && idx < 5200 }}

	first, err := newWrapperWithInvoker(server).GetDialogsResult(t.Context(), DialogOpts{Limit: 100})
	if err != nil || len(first.Dialogs) != 10 || !first.HasMore || first.Next == nil {
		t.Fatalf("%d dialogs, hasMore = %v, next = %v, err = %v; want 10 and a cursor at the bound",
			len(first.Dialogs), first.HasMore, first.Next, err)
	}

	if len(server.requests) != warmDialogsMaxPages {
		t.Errorf("requests = %d, want %d", len(server.requests), warmDialogsMaxPages)
	}

	if ids := walkDialogPages(t, newWrapperWithInvoker(server), 100); !slices.Equal(ids, mainDialogIDs(server)) {
		t.Errorf("ids = %v, want the main chats on both sides of the archive", ids)
	}
}

// A listing names the main folder; the cache warm names none, so that it gets
// whatever the server has.
func TestDialogRequests_OnlyAListingNamesTheMainFolder(t *testing.T) {
	server := &dialogServer{total: 250}
	wrapper := newWrapperWithInvoker(server)

	_, err := wrapper.GetDialogs(t.Context(), DialogOpts{Limit: 1000})
	if err != nil {
		t.Fatalf("GetDialogs: %v", err)
	}

	listed := len(server.requests)

	err = wrapper.warmFolder(t.Context(), 0, time.Time{})
	if err != nil {
		t.Fatalf("warmFolder: %v", err)
	}

	for idx, req := range server.requests {
		if folderID, set := req.GetFolderID(); folderID != 0 || set != (idx < listed) {
			t.Errorf("request %d: folder = %d (set %v), want it set to 0 only in the %d of the listing", idx, folderID, set, listed)
		}
	}
}
