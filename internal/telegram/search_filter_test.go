package telegram

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/tg"
)

func searchFilterCases() map[string]tg.MessagesFilterClass {
	return map[string]tg.MessagesFilterClass{
		SearchFilterPhotos:     &tg.InputMessagesFilterPhotos{},
		SearchFilterVideo:      &tg.InputMessagesFilterVideo{},
		SearchFilterPhotoVideo: &tg.InputMessagesFilterPhotoVideo{},
		SearchFilterDocument:   &tg.InputMessagesFilterDocument{},
		SearchFilterURL:        &tg.InputMessagesFilterURL{},
		SearchFilterGif:        &tg.InputMessagesFilterGif{},
		SearchFilterVoice:      &tg.InputMessagesFilterVoice{},
		SearchFilterMusic:      &tg.InputMessagesFilterMusic{},
		SearchFilterRoundVoice: &tg.InputMessagesFilterRoundVoice{},
		SearchFilterRoundVideo: &tg.InputMessagesFilterRoundVideo{},
		SearchFilterMyMentions: &tg.InputMessagesFilterMyMentions{},
		SearchFilterGeo:        &tg.InputMessagesFilterGeo{},
		SearchFilterContacts:   &tg.InputMessagesFilterContacts{},
		SearchFilterPinned:     &tg.InputMessagesFilterPinned{},
		SearchFilterPoll:       &tg.InputMessagesFilterPoll{},

		SearchFilterChatPhotos:  &tg.InputMessagesFilterChatPhotos{},
		SearchFilterPhoneCalls:  &tg.InputMessagesFilterPhoneCalls{},
		SearchFilterMissedCalls: &tg.InputMessagesFilterPhoneCalls{Missed: true},
	}
}

func TestSearchFilterToTG_MapsEveryName(t *testing.T) {
	for name, want := range searchFilterCases() {
		got, err := searchFilterToTG(name)
		if err != nil {
			t.Errorf("searchFilterToTG(%q) returned error: %v", name, err)

			continue
		}

		if !reflect.DeepEqual(got, want) {
			t.Errorf("searchFilterToTG(%q) = %v, want %v", name, got, want)
		}
	}
}

// The filter reaches the wire in both searches, its missed flag included, and
// the service messages it matches come back.
func TestSearch_ServiceMessageFilters(t *testing.T) {
	inv := &searchInvoker{resp: &tg.MessagesMessagesSlice{
		Count: 9, Messages: []tg.MessageClass{serviceMessage(10, missedVideoCall())},
	}}
	wrapper := newSearchWrapper(inv)

	msgs, _, err := wrapper.SearchMessages(
		context.Background(), searchChatPeer(), "", SearchOpts{Filter: SearchFilterMissedCalls})
	if err != nil || len(msgs) != 1 || msgs[0].Service.Action != ServicePhoneCall {
		t.Errorf("SearchMessages = %+v, err %v, want the missed call", msgs, err)
	}

	page, err := wrapper.SearchGlobal(context.Background(), "", &SearchGlobalOpts{Filter: SearchFilterMissedCalls})
	if err != nil || len(page.Messages) != 1 {
		t.Errorf("SearchGlobal = %+v, err %v, want the missed call", page.Messages, err)
	}

	for _, sent := range []tg.MessagesFilterClass{inv.search.Filter, inv.global.Filter} {
		if calls, ok := sent.(*tg.InputMessagesFilterPhoneCalls); !ok || !calls.Missed {
			t.Errorf("filter = %v, want missed phone calls", sent)
		}
	}
}

func TestSearchFilterToTG_EmptyMeansNoFilter(t *testing.T) {
	got, err := searchFilterToTG("")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if _, ok := got.(*tg.InputMessagesFilterEmpty); !ok {
		t.Errorf("got %T, want *tg.InputMessagesFilterEmpty", got)
	}
}

func TestSearchFilterToTG_UnknownName(t *testing.T) {
	_, err := searchFilterToTG("bogus")
	if !errors.Is(err, ErrUnknownSearchFilter) {
		t.Errorf("got %v, want ErrUnknownSearchFilter", err)
	}
}

func TestIsSearchFilter(t *testing.T) {
	for name := range searchFilterCases() {
		if !IsSearchFilter(name) {
			t.Errorf("IsSearchFilter(%q) = false, want true", name)
		}
	}

	for _, name := range []string{"", "bogus", "PHOTOS"} {
		if IsSearchFilter(name) {
			t.Errorf("IsSearchFilter(%q) = true, want false", name)
		}
	}
}

func TestSearchFilters_SortedAndComplete(t *testing.T) {
	names := SearchFilters()

	if len(names) != len(searchFilterCases()) {
		t.Errorf("SearchFilters() has %d names, want %d", len(names), len(searchFilterCases()))
	}

	if !slices.IsSorted(names) {
		t.Errorf("SearchFilters() must be sorted, got %v", names)
	}
}

func TestIsSearchScope(t *testing.T) {
	for _, scope := range []string{SearchScopeUsers, SearchScopeGroups, SearchScopeChannels} {
		if !IsSearchScope(scope) {
			t.Errorf("IsSearchScope(%q) = false, want true", scope)
		}
	}

	for _, scope := range []string{"", "all", "broadcasts"} {
		if IsSearchScope(scope) {
			t.Errorf("IsSearchScope(%q) = true, want false", scope)
		}
	}
}
