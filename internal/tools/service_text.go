package tools

import (
	"strings"
	"time"
	"unicode"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
)

func servicePhrases() map[string]string {
	return map[string]string{
		telegram.ServiceChatCreated:           "created the group",
		telegram.ServiceChannelCreated:        "created the channel",
		telegram.ServiceMemberJoined:          "joined",
		telegram.ServiceMemberJoinedByLink:    "joined by invite link",
		telegram.ServiceMemberJoinedByRequest: "joined by an approved request",
		telegram.ServiceMembersAdded:          "added",
		telegram.ServiceMemberLeft:            "left",
		telegram.ServiceMemberRemoved:         "removed",
		telegram.ServiceTitleChanged:          "changed the title to",
		telegram.ServicePhotoChanged:          "changed the chat photo",
		telegram.ServicePhotoRemoved:          "removed the chat photo",
		telegram.ServiceMessagePinned:         "pinned a message",
		telegram.ServiceHistoryCleared:        "cleared the chat history",
		telegram.ServiceMigratedTo:            "upgraded to the supergroup",
		telegram.ServiceMigratedFrom:          "upgraded from the basic group",
		telegram.ServiceTopicCreated:          "created the topic",
		telegram.ServiceTopicEdited:           "edited the topic",
		telegram.ServicePhoneCall:             "phone call",
		telegram.ServiceConferenceCall:        "conference call",
		telegram.ServiceGroupCallStarted:      "group call started",
		telegram.ServiceGroupCallEnded:        "group call ended",
		telegram.ServiceAutoDeleteChanged:     "changed the auto-delete timer",
		telegram.ServiceGift:                  "gift:",
		telegram.ServiceGiftOffer:             "offer to buy:",
		telegram.ServiceGiftOfferDeclined:     "offer to buy ended:",
		telegram.ServiceGiftOnchainOffer:      "offer to buy on the blockchain:",
		telegram.ServiceSuggestedPostApproved: "approved a suggested post",
		telegram.ServiceSuggestedPostRejected: "rejected a suggested post",
		telegram.ServiceSuggestedPostPaid:     "suggested post paid for",
		telegram.ServiceSuggestedPostRefunded: "suggested post refunded",
		telegram.ServiceGiveawayStarted:       "started a giveaway of",
		telegram.ServiceGiveawayEnded:         "ended a giveaway of",
		telegram.ServiceGiveawayPrize:         "giveaway prize:",
		telegram.ServicePaymentSent:           "sent a payment",
		telegram.ServicePaymentRefunded:       "payment refunded",
		telegram.ServiceBoostsApplied:         "boosts applied",
		telegram.ServiceGramTransfer:          "Gram transfer",
		telegram.ServiceTonConnectRequest:     "TON Connect request to the wallet",
		telegram.ServiceNoPaidMessagesToken:   "a no-paid-messages token was used",
		telegram.ServiceMessagePriceChanged:   "changed the price of a message",
		telegram.ServiceThemeChanged:          "changed the chat theme",
		telegram.ServiceWallpaperChanged:      "changed the chat wallpaper",
		telegram.ServiceChecklistTasksMarked:  "marked checklist tasks",
		telegram.ServiceChecklistTasksAdded:   "added checklist tasks",
	}
}

// serviceText words a service action on one line. Every name and title in it
// comes from Telegram and goes through singleLine.
func serviceText(action *telegram.ServiceAction) string {
	phrase, known := servicePhrases()[action.Action]
	if !known {
		return strings.TrimSpace(action.Action + " " + action.RawType)
	}

	if action.AutoSettingFrom != nil {
		phrase = "auto-delete timer set automatically from the default of " + servicePeer(action.AutoSettingFrom)
	}

	if giftFamily(action.Action) {
		return giftFamilyText(phrase, action)
	}

	words := []string{phrase}

	if action.Chat != nil {
		words = append(words, servicePeer(action.Chat))
	}

	if action.Title != "" {
		words = append(words, `"`+singleLine(action.Title)+`"`)
	}

	if len(action.Users) > 0 {
		if action.Action != telegram.ServiceMembersAdded && action.Action != telegram.ServiceMemberRemoved {
			words = append(words, "with")
		}

		words = append(words, servicePeers(action.Users))
	}

	text := strings.Join(words, " ")
	if details := serviceDetails(action); len(details) > 0 {
		text += " (" + strings.Join(details, ", ") + ")"
	}

	return text
}

// singleLine blanks what could break the line or drive a terminal: a line
// break in a title would let it forge a metadata line. Format characters stay,
// since an emoji may be joined by them.
func singleLine(text string) string {
	return strings.Map(func(char rune) rune {
		if unicode.IsControl(char) || unicode.In(char, unicode.Zl, unicode.Zp) {
			return ' '
		}

		return char
	}, collapseLineBreaks(text))
}

func servicePeer(ref *telegram.PeerRef) string {
	return formatPeerRef(singleLine(ref.Name), singleLine(ref.Username), ref.Peer)
}

func servicePeers(refs []telegram.PeerRef) string {
	names := make([]string, len(refs))
	for idx := range refs {
		names[idx] = servicePeer(&refs[idx])
	}

	return strings.Join(names, ", ")
}

func serviceDetails(action *telegram.ServiceAction) []string {
	var details []string

	if action.Inviter != nil {
		details = append(details, "link of "+servicePeer(action.Inviter))
	}

	details = appendFlag(details, action.Closed, "closed", "reopened")
	details = appendFlag(details, action.Hidden, "hidden", "unhidden")

	if action.Action == telegram.ServiceAutoDeleteChanged {
		if action.Period == 0 {
			return append(details, "off")
		}

		return append(details, formatSeconds(action.Period))
	}

	details = append(details, checklistDetails(action)...)

	return append(details, callDetails(action)...)
}

func callDetails(action *telegram.ServiceAction) []string {
	var details []string

	if action.Outgoing {
		details = append(details, "outgoing")
	}

	if action.Video {
		details = append(details, "video")
	}

	if action.Reason != "" {
		details = append(details, action.Reason)
	}

	if action.Active {
		details = append(details, "in the call now")
	}

	if action.Duration > 0 {
		details = append(details, formatSeconds(action.Duration))
	}

	return details
}

func appendFlag(details []string, flag *bool, set, unset string) []string {
	switch {
	case flag == nil:
		return details
	case *flag:
		return append(details, set)
	default:
		return append(details, unset)
	}
}

func formatSeconds(seconds int) string {
	return (time.Duration(seconds) * time.Second).String()
}
