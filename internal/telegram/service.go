package telegram

import "github.com/gotd/td/tg"

// Actions a service message reports in ServiceAction.Action.
const (
	ServiceChatCreated           = "chat_created"
	ServiceChannelCreated        = "channel_created"
	ServiceMemberJoined          = "member_joined"
	ServiceMemberJoinedByLink    = "member_joined_by_link"
	ServiceMemberJoinedByRequest = "member_joined_by_request"
	ServiceMembersAdded          = "members_added"
	ServiceMemberLeft            = "member_left"
	ServiceMemberRemoved         = "member_removed"
	ServiceTitleChanged          = "title_changed"
	ServicePhotoChanged          = "photo_changed"
	ServicePhotoRemoved          = "photo_removed"
	ServiceMessagePinned         = "message_pinned"
	ServiceHistoryCleared        = "history_cleared"
	ServiceMigratedTo            = "migrated_to"
	ServiceMigratedFrom          = "migrated_from"
	ServiceTopicCreated          = "topic_created"
	ServiceTopicEdited           = "topic_edited"
	ServicePhoneCall             = "phone_call"
	ServiceConferenceCall        = "conference_call"
	ServiceGroupCallStarted      = "group_call_started"
	ServiceGroupCallEnded        = "group_call_ended"
	ServiceAutoDeleteChanged     = "auto_delete_changed"
	ServiceGift                  = "gift"
	ServiceGiftOffer             = "gift_offer"
	ServiceGiftOfferDeclined     = "gift_offer_declined"
	ServiceGiftOnchainOffer      = "gift_onchain_offer"
	ServiceSuggestedPostApproved = "suggested_post_approved"
	ServiceSuggestedPostRejected = "suggested_post_rejected"
	ServiceSuggestedPostPaid     = "suggested_post_paid"
	ServiceSuggestedPostRefunded = "suggested_post_refunded"
	ServiceGiveawayStarted       = "giveaway_started"
	ServiceGiveawayEnded         = "giveaway_ended"
	ServiceGiveawayPrize         = "giveaway_prize"
	ServicePaymentSent           = "payment_sent"
	ServicePaymentRefunded       = "payment_refunded"
	ServiceBoostsApplied         = "boosts_applied"
	ServiceGramTransfer          = "gram_transfer"
	ServiceTonConnectRequest     = "ton_connect_request"
	ServiceNoPaidMessagesToken   = "no_paid_messages_token_used"
	ServiceMessagePriceChanged   = "message_price_changed"
	ServiceThemeChanged          = "theme_changed"
	ServiceWallpaperChanged      = "wallpaper_changed"
	ServiceChecklistTasksMarked  = "checklist_tasks_marked"
	ServiceChecklistTasksAdded   = "checklist_tasks_added"
	ServiceOther                 = "other"
)

// ServiceActions returns every value ServiceAction.Action can carry.
func ServiceActions() []string {
	return []string{
		ServiceChatCreated,
		ServiceChannelCreated,
		ServiceMemberJoined,
		ServiceMemberJoinedByLink,
		ServiceMemberJoinedByRequest,
		ServiceMembersAdded,
		ServiceMemberLeft,
		ServiceMemberRemoved,
		ServiceTitleChanged,
		ServicePhotoChanged,
		ServicePhotoRemoved,
		ServiceMessagePinned,
		ServiceHistoryCleared,
		ServiceMigratedTo,
		ServiceMigratedFrom,
		ServiceTopicCreated,
		ServiceTopicEdited,
		ServicePhoneCall,
		ServiceConferenceCall,
		ServiceGroupCallStarted,
		ServiceGroupCallEnded,
		ServiceAutoDeleteChanged,
		ServiceGift,
		ServiceGiftOffer,
		ServiceGiftOfferDeclined,
		ServiceGiftOnchainOffer,
		ServiceSuggestedPostApproved,
		ServiceSuggestedPostRejected,
		ServiceSuggestedPostPaid,
		ServiceSuggestedPostRefunded,
		ServiceGiveawayStarted,
		ServiceGiveawayEnded,
		ServiceGiveawayPrize,
		ServicePaymentSent,
		ServicePaymentRefunded,
		ServiceBoostsApplied,
		ServiceGramTransfer,
		ServiceTonConnectRequest,
		ServiceNoPaidMessagesToken,
		ServiceMessagePriceChanged,
		ServiceThemeChanged,
		ServiceWallpaperChanged,
		ServiceChecklistTasksMarked,
		ServiceChecklistTasksAdded,
		ServiceOther,
	}
}

const callMissed = "missed"

// ServiceAction says what a service message reports. The message's sender is
// normally who did it; with AutoSettingFrom set, nobody did it by hand.
type ServiceAction struct {
	Action   string    `json:"action"`
	Users    []PeerRef `json:"users,omitempty"`    // whom it was done to, who else is in the call, or who refunded
	Inviter  *PeerRef  `json:"inviter,omitempty"`  // owner of the invite link used
	Title    string    `json:"title,omitempty"`    // of the chat, topic or gift, or the dApp's name
	Chat     *PeerRef  `json:"chat,omitempty"`     // other side of a basic group's upgrade, or the chat a prize or gift code boosts
	Closed   *bool     `json:"closed,omitempty"`   // topic edits: nil = not changed
	Hidden   *bool     `json:"hidden,omitempty"`   // topic edits: nil = not changed
	Outgoing bool      `json:"outgoing,omitempty"` // calls: this account made it
	Video    bool      `json:"video,omitempty"`
	Active   bool      `json:"active,omitempty"`   // conference calls: this account is in it now
	Reason   string    `json:"reason,omitempty"`   // why a call ended
	Duration int       `json:"duration,omitempty"` // of a call, in seconds
	Period   int       `json:"period,omitempty"`   // auto-delete timer in seconds; 0 = turned off
	// AutoSettingFrom is set when nobody changed the auto-delete timer by hand:
	// it came from this participant's default for new chats.
	AutoSettingFrom *PeerRef `json:"autoSettingFrom,omitempty"`

	Gift     string   `json:"gift,omitempty"`     // one of ServiceGiftKinds
	Origin   string   `json:"origin,omitempty"`   // one of ServiceGiftOrigins; empty for a plain new gift
	GiftFrom *PeerRef `json:"giftFrom,omitempty"` // nil when Telegram names no giver
	Number   int      `json:"number,omitempty"`   // of a collectible within its series
	Stars    int64    `json:"stars,omitempty"`    // given, not paid
	Days     int      `json:"days,omitempty"`     // of Telegram Premium
	Message  string   `json:"message,omitempty"`  // the giver's own words, or why a suggested post was rejected
	Refunded bool     `json:"refunded,omitempty"`
	// Amount is in the smallest unit of Currency; one XTR is one Star.
	Amount   int64  `json:"amount,omitempty"`
	Currency string `json:"currency,omitempty"`
	// CryptoAmount is a decimal string, since nanotons can outgrow the 2^53 a
	// JSON number keeps exact in many clients.
	CryptoAmount   string `json:"cryptoAmount,omitempty"`
	CryptoCurrency string `json:"cryptoCurrency,omitempty"`
	// CryptoRefund, for a declined, expired or canceled offer, and CryptoFine,
	// for a canceled one, are in the unit of CryptoAmount. For those states empty
	// means unknown, and "0" that there was none.
	CryptoRefund   string `json:"cryptoRefund,omitempty"`
	CryptoFine     string `json:"cryptoFine,omitempty"`
	FeeBasisPoints int    `json:"feeBasisPoints,omitempty"` // paid by the buyer on top of the price; 1 is 0.01%
	Buyer          bool   `json:"buyer,omitempty"`          // this account made the offer on the blockchain
	OnRampProvider string `json:"onRampProvider,omitempty"` // set only for an on-ramp deposit
	Recurring      bool   `json:"recurring,omitempty"`
	Count          int    `json:"count,omitempty"` // giveaway winners, refunded messages or boosts
	UnclaimedCount int    `json:"unclaimedCount,omitempty"`
	Unclaimed      bool   `json:"unclaimed,omitempty"` // the prize had no winner and went back
	DirectMessages bool   `json:"directMessages,omitempty"`
	Theme          string `json:"theme,omitempty"`
	ForBoth        bool   `json:"forBoth,omitempty"`
	State          string `json:"state,omitempty"`     // one of ServiceOfferStates; empty when Telegram marks none
	ExpiresAt      int    `json:"expiresAt,omitempty"` // Unix time
	// ScheduleDate is the Unix time an approved suggested post is scheduled for.
	ScheduleDate   int  `json:"scheduleDate,omitempty"`
	BalanceTooLow  bool `json:"balanceTooLow,omitempty"`  // approved, but the user cannot pay for the post yet
	PayerInitiated bool `json:"payerInitiated,omitempty"` // the payer refunded the Stars; otherwise the post was deleted

	CompletedTasks   []int           `json:"completedTasks,omitempty"`   // IDs of checklist tasks
	UncompletedTasks []int           `json:"uncompletedTasks,omitempty"` // IDs of checklist tasks
	Tasks            []ChecklistTask `json:"tasks,omitempty"`            // added to a checklist

	RawType string `json:"rawType,omitempty"` // TL constructor behind ServiceOther
}

func convertServiceMessage(raw *tg.MessageService) Message {
	msg := Message{
		ID:      raw.ID,
		Out:     raw.Out,
		Date:    raw.Date,
		Type:    MessageTypeService,
		PeerID:  extractPeerID(raw.PeerID),
		ReplyTo: extractReplyTo(raw.ReplyTo),
		TopicID: extractTopicID(raw.ReplyTo),
		Service: serviceAction(raw),
	}
	msg.FromID, msg.FromType = extractFromIDAndType(raw.FromID)

	return msg
}

func serviceAction(raw *tg.MessageService) *ServiceAction {
	action := memberAction(raw)
	if action == nil {
		action = chatAction(raw.Action)
	}

	if action == nil {
		action = topicAction(raw.Action)
	}

	if action == nil {
		action = callAction(raw)
	}

	if action == nil {
		action = giftFamilyAction(raw.Action)
	}

	if action == nil {
		action = checklistAction(raw.Action)
	}

	if action == nil {
		action = &ServiceAction{Action: ServiceOther}
		if raw.Action != nil {
			action.RawType = raw.Action.TypeName()
		}
	}

	return action
}

func memberAction(raw *tg.MessageService) *ServiceAction {
	switch typed := raw.Action.(type) {
	case *tg.MessageActionChatAddUser:
		if len(typed.Users) == 1 && isSender(raw, typed.Users[0]) {
			return &ServiceAction{Action: ServiceMemberJoined}
		}

		return &ServiceAction{Action: ServiceMembersAdded, Users: userPeerRefs(typed.Users)}
	case *tg.MessageActionChatJoinedByLink:
		return &ServiceAction{
			Action:  ServiceMemberJoinedByLink,
			Inviter: &PeerRef{Peer: InputPeer{Type: PeerUser, ID: typed.InviterID}},
		}
	case *tg.MessageActionChatJoinedByRequest:
		return &ServiceAction{Action: ServiceMemberJoinedByRequest}
	case *tg.MessageActionChatDeleteUser:
		if isSender(raw, typed.UserID) {
			return &ServiceAction{Action: ServiceMemberLeft}
		}

		return &ServiceAction{Action: ServiceMemberRemoved, Users: userPeerRefs([]int64{typed.UserID})}
	default:
		return nil
	}
}

func isSender(raw *tg.MessageService, userID int64) bool {
	fromID, fromType := extractFromIDAndType(raw.FromID)

	return fromType == PeerUser && fromID == userID
}

func chatAction(action tg.MessageActionClass) *ServiceAction {
	switch typed := action.(type) {
	case *tg.MessageActionChatCreate:
		return &ServiceAction{Action: ServiceChatCreated, Title: typed.Title, Users: userPeerRefs(typed.Users)}
	case *tg.MessageActionChannelCreate:
		return &ServiceAction{Action: ServiceChannelCreated, Title: typed.Title}
	case *tg.MessageActionChatEditTitle:
		return &ServiceAction{Action: ServiceTitleChanged, Title: typed.Title}
	case *tg.MessageActionChatEditPhoto:
		return &ServiceAction{Action: ServicePhotoChanged}
	case *tg.MessageActionChatDeletePhoto:
		return &ServiceAction{Action: ServicePhotoRemoved}
	case *tg.MessageActionPinMessage:
		return &ServiceAction{Action: ServiceMessagePinned}
	case *tg.MessageActionHistoryClear:
		return &ServiceAction{Action: ServiceHistoryCleared}
	case *tg.MessageActionSetMessagesTTL:
		return autoDeleteAction(typed)
	default:
		return migrationAction(action)
	}
}

func autoDeleteAction(raw *tg.MessageActionSetMessagesTTL) *ServiceAction {
	action := &ServiceAction{Action: ServiceAutoDeleteChanged, Period: raw.Period}

	if userID, automatic := raw.GetAutoSettingFrom(); automatic {
		action.AutoSettingFrom = &PeerRef{Peer: InputPeer{Type: PeerUser, ID: userID}}
	}

	return action
}

func migrationAction(action tg.MessageActionClass) *ServiceAction {
	switch typed := action.(type) {
	case *tg.MessageActionChatMigrateTo:
		return &ServiceAction{
			Action: ServiceMigratedTo,
			Chat:   &PeerRef{Peer: InputPeer{Type: PeerChannel, ID: typed.ChannelID}},
		}
	case *tg.MessageActionChannelMigrateFrom:
		return &ServiceAction{
			Action: ServiceMigratedFrom,
			Chat:   &PeerRef{Peer: InputPeer{Type: PeerChat, ID: typed.ChatID}, Name: typed.Title},
		}
	default:
		return nil
	}
}

func topicAction(action tg.MessageActionClass) *ServiceAction {
	switch typed := action.(type) {
	case *tg.MessageActionTopicCreate:
		return &ServiceAction{Action: ServiceTopicCreated, Title: typed.Title}
	case *tg.MessageActionTopicEdit:
		edit := &ServiceAction{Action: ServiceTopicEdited, Title: typed.Title}

		if closed, changed := typed.GetClosed(); changed {
			edit.Closed = &closed
		}

		if hidden, changed := typed.GetHidden(); changed {
			edit.Hidden = &hidden
		}

		return edit
	default:
		return nil
	}
}

func callAction(raw *tg.MessageService) *ServiceAction {
	switch typed := raw.Action.(type) {
	case *tg.MessageActionPhoneCall:
		return &ServiceAction{
			Action: ServicePhoneCall, Outgoing: raw.Out, Video: typed.Video,
			Reason: callEndReason(typed.Reason), Duration: typed.Duration,
		}
	case *tg.MessageActionConferenceCall:
		call := &ServiceAction{
			Action: ServiceConferenceCall, Outgoing: raw.Out, Video: typed.Video, Active: typed.Active,
			Duration: typed.Duration,
		}

		if typed.Missed {
			call.Reason = callMissed
		}

		for _, other := range typed.OtherParticipants {
			call.Users = append(call.Users, PeerRef{Peer: extractPeerID(other)})
		}

		return call
	case *tg.MessageActionGroupCall:
		// Telegram sets the duration only on a call that is over.
		if duration, ended := typed.GetDuration(); ended {
			return &ServiceAction{Action: ServiceGroupCallEnded, Duration: duration}
		}

		return &ServiceAction{Action: ServiceGroupCallStarted}
	default:
		return nil
	}
}

func callEndReason(reason tg.PhoneCallDiscardReasonClass) string {
	switch reason.(type) {
	case *tg.PhoneCallDiscardReasonMissed:
		return callMissed
	case *tg.PhoneCallDiscardReasonDisconnect:
		return "disconnect"
	case *tg.PhoneCallDiscardReasonHangup:
		return "hangup"
	case *tg.PhoneCallDiscardReasonBusy:
		return "busy"
	case *tg.PhoneCallDiscardReasonMigrateConferenceCall:
		return "moved_to_conference"
	default:
		return ""
	}
}

func userPeerRefs(ids []int64) []PeerRef {
	refs := make([]PeerRef, len(ids))
	for idx, userID := range ids {
		refs[idx].Peer = InputPeer{Type: PeerUser, ID: userID}
	}

	return refs
}

func fillServiceRefs(action *ServiceAction, users, chats map[int64]peerRef) {
	for idx := range action.Users {
		fillPeerRef(&action.Users[idx], users, chats)
	}

	fillPeerRef(action.Inviter, users, chats)
	fillPeerRef(action.Chat, users, chats)
	fillPeerRef(action.AutoSettingFrom, users, chats)
	fillPeerRef(action.GiftFrom, users, chats)
}

func fillPeerRef(target *PeerRef, users, chats map[int64]peerRef) {
	if target == nil {
		return
	}

	if ref, ok := lookupRefByPeer(target.Peer, users, chats); ok {
		applyPeerRef(&target.Name, &target.Username, ref)
	}
}

func withoutService(msgs []Message) []Message {
	kept := make([]Message, 0, len(msgs))

	for idx := range msgs {
		if msgs[idx].Service == nil {
			kept = append(kept, msgs[idx])
		}
	}

	return kept
}
