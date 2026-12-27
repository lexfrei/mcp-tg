package telegram

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/gotd/td/tg"
)

const (
	testExampleURL = "https://example.com"
	testLangGo     = "go"
)

func TestConvertEntities_Nil(t *testing.T) {
	got := ConvertEntities(nil)
	if got != nil {
		t.Errorf("ConvertEntities(nil) = %v, want nil", got)
	}
}

func TestConvertEntities_Empty(t *testing.T) {
	got := ConvertEntities([]tg.MessageEntityClass{})
	if got != nil {
		t.Errorf("ConvertEntities([]) = %v, want nil", got)
	}
}

func TestConvertEntities_Bold(t *testing.T) {
	raw := []tg.MessageEntityClass{
		&tg.MessageEntityBold{Offset: 0, Length: 5},
	}

	got := ConvertEntities(raw)

	if len(got) != 1 {
		t.Fatalf("len = %d, want 1", len(got))
	}

	if got[0].Type != EntityTypeBold {
		t.Errorf("Type = %q, want %q", got[0].Type, EntityTypeBold)
	}

	if got[0].Offset != 0 || got[0].Length != 5 {
		t.Errorf("Offset=%d Length=%d, want 0/5", got[0].Offset, got[0].Length)
	}
}

func TestConvertEntities_TextURL(t *testing.T) {
	raw := []tg.MessageEntityClass{
		&tg.MessageEntityTextURL{Offset: 10, Length: 4, URL: testExampleURL},
	}

	got := ConvertEntities(raw)

	if len(got) != 1 {
		t.Fatalf("len = %d, want 1", len(got))
	}

	if got[0].Type != EntityTypeTextURL {
		t.Errorf("Type = %q, want %q", got[0].Type, EntityTypeTextURL)
	}

	if got[0].URL != testExampleURL {
		t.Errorf("URL = %q, want %q", got[0].URL, testExampleURL)
	}
}

func TestConvertEntities_Pre(t *testing.T) {
	raw := []tg.MessageEntityClass{
		&tg.MessageEntityPre{Offset: 0, Length: 20, Language: "go"},
	}

	got := ConvertEntities(raw)

	if len(got) != 1 {
		t.Fatalf("len = %d, want 1", len(got))
	}

	if got[0].Language != testLangGo {
		t.Errorf("Language = %q, want %q", got[0].Language, testLangGo)
	}
}

func TestConvertEntities_MentionName(t *testing.T) {
	raw := []tg.MessageEntityClass{
		&tg.MessageEntityMentionName{Offset: 0, Length: 5, UserID: 42},
	}

	got := ConvertEntities(raw)

	if len(got) != 1 {
		t.Fatalf("len = %d, want 1", len(got))
	}

	if got[0].UserID != 42 {
		t.Errorf("UserID = %d, want 42", got[0].UserID)
	}
}

func TestConvertEntities_CustomEmoji(t *testing.T) {
	raw := []tg.MessageEntityClass{
		&tg.MessageEntityCustomEmoji{Offset: 0, Length: 2, DocumentID: 12345},
	}

	got := ConvertEntities(raw)

	if len(got) != 1 {
		t.Fatalf("len = %d, want 1", len(got))
	}

	if got[0].Type != EntityTypeCustomEmoji {
		t.Errorf("Type = %q, want %q", got[0].Type, EntityTypeCustomEmoji)
	}

	if got[0].CustomEmojiID != "12345" {
		t.Errorf("CustomEmojiID = %q, want 12345", got[0].CustomEmojiID)
	}
}

func TestConvertEntities_DateTime(t *testing.T) {
	const when = 1647531900

	for want, date := range map[string]tg.MessageEntityFormattedDate{
		"":    {},
		"r":   {Relative: true},
		"wdt": {DayOfWeek: true, ShortDate: true, ShortTime: true},
		"DT":  {LongDate: true, LongTime: true},
	} {
		date.Offset, date.Length, date.Date = 1, 2, when

		got := ConvertEntities([]tg.MessageEntityClass{&date})
		if len(got) != 1 || got[0] != (Entity{Type: "date_time", Offset: 1, Length: 2, UnixTime: when, DateTimeFormat: want}) {
			t.Errorf("%+v converts to %+v, want a date_time with the format %q", date, got, want)
		}
	}
}

func TestConvertEntities_AnExpandableQuoteIsABlockquote(t *testing.T) {
	expandable := ConvertEntities([]tg.MessageEntityClass{&tg.MessageEntityBlockquote{Length: 1, Collapsed: true}})
	plain := ConvertEntities([]tg.MessageEntityClass{&tg.MessageEntityBlockquote{Length: 1}})

	if len(plain) != 1 || !reflect.DeepEqual(expandable, plain) {
		t.Errorf("an expandable quote is read as %+v, a plain one as %+v", expandable, plain)
	}
}

// Decoding into any parses a JSON number as float64, which is what
// JavaScript's JSON.parse does as well.
func TestEntity_CustomEmojiIDSurvivesAFloat64Decoder(t *testing.T) {
	raw, err := json.Marshal(ConvertEntities([]tg.MessageEntityClass{
		&tg.MessageEntityCustomEmoji{Length: 2, DocumentID: 5181593617004757506},
	}))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var decoded []map[string]any

	err = json.Unmarshal(raw, &decoded)
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if got := decoded[0]["customEmojiId"]; got != "5181593617004757506" {
		t.Errorf("customEmojiId = %v (%T), want the string 5181593617004757506", got, got)
	}
}

func TestConvertEntities_Mixed(t *testing.T) {
	raw := []tg.MessageEntityClass{
		&tg.MessageEntityBold{Offset: 0, Length: 5},
		&tg.MessageEntityItalic{Offset: 6, Length: 5},
		&tg.MessageEntityCode{Offset: 12, Length: 4},
		&tg.MessageEntityURL{Offset: 17, Length: 20},
	}

	got := ConvertEntities(raw)

	if len(got) != 4 {
		t.Fatalf("len = %d, want 4", len(got))
	}

	types := []string{EntityTypeBold, EntityTypeItalic, EntityTypeCode, EntityTypeURL}
	for idx, want := range types {
		if got[idx].Type != want {
			t.Errorf("entity[%d].Type = %q, want %q", idx, got[idx].Type, want)
		}
	}
}

func TestConvertMessage_WithEntities(t *testing.T) {
	raw := &tg.Message{
		ID:      42,
		Date:    1700000000,
		Message: "hello world",
		Entities: []tg.MessageEntityClass{
			&tg.MessageEntityBold{Offset: 6, Length: 5},
		},
	}

	got := ConvertMessage(raw)

	if len(got.Entities) != 1 {
		t.Fatalf("Entities len = %d, want 1", len(got.Entities))
	}

	if got.Entities[0].Type != EntityTypeBold {
		t.Errorf("Type = %q, want bold", got.Entities[0].Type)
	}
}

func TestConvertMessage_NoEntities(t *testing.T) {
	raw := &tg.Message{
		ID:      42,
		Date:    1700000000,
		Message: "plain text",
	}

	got := ConvertMessage(raw)

	if got.Entities != nil {
		t.Errorf("Entities = %v, want nil for plain message", got.Entities)
	}
}

// TestIsFormattingEntity_ExcludesServerAutoDetected pins the split that
// keeps entitiesParsed honest: Telegram adds url/mention/hashtag and
// friends to any message on its own, so they are not evidence that a
// parseMode did anything.
func TestIsFormattingEntity_ExcludesServerAutoDetected(t *testing.T) {
	formatting := []string{
		EntityTypeBold, EntityTypeItalic, EntityTypeUnderline, EntityTypeStrike,
		EntityTypeSpoiler, EntityTypeCode, EntityTypePre, EntityTypeBlockquote,
		EntityTypeTextURL, EntityTypeMentionName, EntityTypeCustomEmoji, EntityTypeDateTime,
	}

	for _, entityType := range formatting {
		if !IsFormattingEntity(entityType) {
			t.Errorf("IsFormattingEntity(%q) = false, want true", entityType)
		}
	}

	autoDetected := []string{
		EntityTypeURL, EntityTypeMention, EntityTypeHashtag, EntityTypeCashtag,
		EntityTypeBotCommand, EntityTypeEmail, EntityTypePhone,
	}

	for _, entityType := range autoDetected {
		if IsFormattingEntity(entityType) {
			t.Errorf("IsFormattingEntity(%q) = true, want false — the server adds it unasked", entityType)
		}
	}

	// The allow-list must fail safe: an unmapped or future type (Telegram
	// auto-detects bank cards today, and this package may convert them
	// tomorrow) counts as formatting only if it is explicitly listed.
	for _, entityType := range []string{"bank_card", "", "some_future_type"} {
		if IsFormattingEntity(entityType) {
			t.Errorf("IsFormattingEntity(%q) = true — unknown types must not count as parsed markdown", entityType)
		}
	}
}
