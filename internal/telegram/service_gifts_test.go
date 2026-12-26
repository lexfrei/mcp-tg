package telegram

import (
	"encoding/base64"
	"encoding/json"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/gotd/td/tg"
)

func channelRefTo(id int64) *PeerRef {
	return &PeerRef{Peer: InputPeer{Type: PeerChannel, ID: id}}
}

func collectible() *tg.StarGiftUnique {
	return &tg.StarGiftUnique{ID: 1, Title: "Plush Pepe", Num: 12, Slug: "PlushPepe-12"}
}

func collectibleAction(origin string) ServiceAction {
	return ServiceAction{Action: ServiceGift, Gift: GiftCollectible, Title: "Plush Pepe", Number: 12, Origin: origin}
}

func withPrice(action ServiceAction, amount int64) ServiceAction {
	action.Amount, action.Currency = amount, "XTR"

	return action
}

func withCrypto(action ServiceAction, amount string) ServiceAction {
	action.CryptoAmount, action.CryptoCurrency = amount, "TON"

	return action
}

type serviceCase struct {
	action tg.MessageActionClass
	want   ServiceAction
}

func checkServiceCases(t *testing.T, cases map[string]serviceCase) {
	t.Helper()

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := convertServiceMessage(serviceMessage(3, tc.action))

			if got.Text != "" {
				t.Errorf("text = %q, want none", got.Text)
			}

			if !reflect.DeepEqual(*got.Service, tc.want) {
				t.Errorf("service = %+v, want %+v", *got.Service, tc.want)
			}
		})
	}
}

func TestConvertServiceMessage_SubscriptionAndCurrencyGifts(t *testing.T) {
	bob := userRefTo(8)
	note := tg.TextWithEntities{Text: "Happy birthday"}

	checkServiceCases(t, map[string]serviceCase{
		"premium": {
			action: &tg.MessageActionGiftPremium{
				Currency: "USD", Amount: 1499, Days: 90, CryptoCurrency: "TON", CryptoAmount: 9007199254740993, Message: note,
			},
			want: ServiceAction{
				Action: ServiceGift, Gift: GiftPremium, Days: 90, Amount: 1499, Currency: "USD",
				CryptoAmount: "9007199254740993", CryptoCurrency: "TON", Message: "Happy birthday",
			},
		},
		"premium code": {
			action: &tg.MessageActionGiftCode{
				BoostPeer: &tg.PeerChannel{ChannelID: 9}, Days: 30, Slug: "code", Unclaimed: true, Message: note,
			},
			want: ServiceAction{
				Action: ServiceGift, Gift: GiftPremiumCode, Days: 30, Chat: channelRefTo(9), Message: "Happy birthday",
			},
		},
		"stars": {
			action: &tg.MessageActionGiftStars{Currency: "EUR", Amount: 199, Stars: 100, TransactionID: "tx"},
			want:   ServiceAction{Action: ServiceGift, Gift: GiftStars, Stars: 100, Amount: 199, Currency: "EUR"},
		},
		"ton": {
			action: &tg.MessageActionGiftTon{Currency: "USD", Amount: 300, CryptoCurrency: "TON", CryptoAmount: 1000000000},
			want: withCrypto(
				ServiceAction{Action: ServiceGift, Gift: GiftTon, Amount: 300, Currency: "USD"}, "1000000000"),
		},
		"star gift": {
			action: &tg.MessageActionStarGift{
				Gift: &tg.StarGift{ID: 1, Stars: 50, Title: "Cake"}, Message: note, Refunded: true,
				FromID: &tg.PeerUser{UserID: 8}, Peer: &tg.PeerChannel{ChannelID: 9},
			},
			want: withPrice(ServiceAction{
				Action: ServiceGift, Gift: GiftStarGift, Title: "Cake", Message: "Happy birthday", Refunded: true,
				GiftFrom: &bob, Users: []PeerRef{*channelRefTo(9)},
			}, 50),
		},
		"star gift won for somebody else": {
			action: &tg.MessageActionStarGift{
				Gift: &tg.StarGift{Stars: 50}, AuctionAcquired: true, GiftNum: 4,
				Peer: &tg.PeerUser{UserID: 7}, ToID: &tg.PeerUser{UserID: 8},
			},
			want: withPrice(ServiceAction{
				Action: ServiceGift, Gift: GiftStarGift, Origin: GiftOriginAuction, Number: 4, Users: []PeerRef{bob},
			}, 50),
		},
	})
}

func TestConvertServiceMessage_StarGiftPriceCountsTheUpgradePaidWithIt(t *testing.T) {
	gift := &tg.StarGift{Stars: 50}
	plain := ServiceAction{Action: ServiceGift, Gift: GiftStarGift}
	upgrade := plain
	upgrade.Origin = GiftOriginPrepaidUpgrade

	checkServiceCases(t, map[string]serviceCase{
		"bought together": {
			action: &tg.MessageActionStarGift{Gift: gift, UpgradeStars: 25}, want: withPrice(plain, 75),
		},
		"upgrade bought later": {
			action: &tg.MessageActionStarGift{Gift: gift, UpgradeStars: 25, UpgradeSeparate: true}, want: withPrice(plain, 50),
		},
		"notice of a prepaid upgrade": {
			action: &tg.MessageActionStarGift{Gift: gift, UpgradeStars: 25, PrepaidUpgrade: true}, want: withPrice(upgrade, 25),
		},
	})
}

func TestConvertServiceMessage_CollectibleOrigins(t *testing.T) {
	stars, ton := &tg.StarsAmount{Amount: 700}, &tg.StarsTonAmount{Amount: 2500000000}
	downgraded := withPrice(ServiceAction{
		Action: ServiceGift, Gift: GiftStarGift, Origin: GiftOriginUpgrade, Refunded: true,
	}, 0)
	downgraded.Currency = ""

	checkServiceCases(t, map[string]serviceCase{
		"transfer": {
			action: &tg.MessageActionStarGiftUnique{Gift: collectible(), Transferred: true},
			want:   collectibleAction(GiftOriginTransfer),
		},
		"upgrade": {
			action: &tg.MessageActionStarGiftUnique{Gift: collectible(), Upgrade: true},
			want:   collectibleAction(GiftOriginUpgrade),
		},
		"prepaid upgrade": {
			action: &tg.MessageActionStarGiftUnique{Gift: collectible(), Upgrade: true, PrepaidUpgrade: true},
			want:   collectibleAction(GiftOriginPrepaidUpgrade),
		},
		"resale for Stars": {
			action: &tg.MessageActionStarGiftUnique{Gift: collectible(), Transferred: true, ResaleAmount: stars},
			want:   withPrice(collectibleAction(GiftOriginResale), 700),
		},
		"resale for TON": {
			action: &tg.MessageActionStarGiftUnique{Gift: collectible(), ResaleAmount: ton},
			want:   withCrypto(collectibleAction(GiftOriginResale), "2500000000"),
		},
		"offer": {
			action: &tg.MessageActionStarGiftUnique{Gift: collectible(), FromOffer: true, ResaleAmount: stars},
			want:   withPrice(collectibleAction(GiftOriginOffer), 700),
		},
		"blockchain": {
			action: &tg.MessageActionStarGiftUnique{Gift: collectible(), Assigned: true, FromOffer: true},
			want:   collectibleAction(GiftOriginBlockchain),
		},
		"bought on the blockchain": {
			action: &tg.MessageActionStarGiftUnique{Gift: collectible(), Assigned: true, ResaleAmount: ton},
			want:   withCrypto(collectibleAction(GiftOriginBlockchain), "2500000000"),
		},
		"craft": {
			action: &tg.MessageActionStarGiftUnique{Gift: collectible(), Craft: true, Upgrade: true},
			want:   collectibleAction(GiftOriginCraft),
		},
		"refunded upgrade is a regular gift again": {
			action: &tg.MessageActionStarGiftUnique{Gift: &tg.StarGift{Stars: 50}, Upgrade: true, Refunded: true},
			want:   downgraded,
		},
	})
}

func TestConvertServiceMessage_CollectibleOffers(t *testing.T) {
	stars, ton := &tg.StarsAmount{Amount: 700}, &tg.StarsTonAmount{Amount: 9007199254740993}
	offer := func(action, state string) ServiceAction {
		return ServiceAction{Action: action, Gift: GiftCollectible, Title: "Plush Pepe", Number: 12, State: state}
	}
	unanswered := withPrice(offer(ServiceGiftOffer, ""), 700)
	unanswered.ExpiresAt = 1700000000

	checkServiceCases(t, map[string]serviceCase{
		"unanswered": {
			action: &tg.MessageActionStarGiftPurchaseOffer{Gift: collectible(), Price: stars, ExpiresAt: 1700000000},
			want:   unanswered,
		},
		"accepted": {
			action: &tg.MessageActionStarGiftPurchaseOffer{Gift: collectible(), Price: ton, Accepted: true},
			want:   withCrypto(offer(ServiceGiftOffer, OfferAccepted), "9007199254740993"),
		},
		"declined": {
			action: &tg.MessageActionStarGiftPurchaseOffer{Gift: collectible(), Price: stars, Declined: true},
			want:   withPrice(offer(ServiceGiftOffer, OfferDeclined), 700),
		},
		"notice that it was declined": {
			action: &tg.MessageActionStarGiftPurchaseOfferDeclined{Gift: collectible(), Price: stars},
			want:   withPrice(offer(ServiceGiftOfferDeclined, OfferDeclined), 700),
		},
		"notice that it expired": {
			action: &tg.MessageActionStarGiftPurchaseOfferDeclined{Gift: collectible(), Price: ton, Expired: true},
			want:   withCrypto(offer(ServiceGiftOfferDeclined, OfferExpired), "9007199254740993"),
		},
	})
}

func TestConvertServiceMessage_OnchainOffers(t *testing.T) {
	want := func(state string) ServiceAction {
		return ServiceAction{
			Action: ServiceGiftOnchainOffer, Gift: GiftCollectible, Title: "Plush Pepe", Number: 12, State: state,
			CryptoAmount: "9007199254740993", CryptoCurrency: "TON", FeeBasisPoints: 250, ExpiresAt: 1700000000,
		}
	}
	raw := func(change func(*tg.MessageActionStarGiftOnchainOffer)) *tg.MessageActionStarGiftOnchainOffer {
		offer := &tg.MessageActionStarGiftOnchainOffer{
			Gift: collectible(), OfferID: 1, Amount: 9007199254740993, FeeBps: 250, ExpiresAt: 1700000000,
			OfferAddress: "address",
		}
		change(offer)

		return offer
	}

	bought := want("")
	bought.Buyer = true

	declined := want(OfferDeclined)
	declined.CryptoRefund = "9007199254740995"

	canceled := want(OfferCanceled)
	canceled.CryptoRefund, canceled.CryptoFine = "0", "7"

	freeRefund := want(OfferExpired)
	freeRefund.CryptoAmount, freeRefund.CryptoRefund = "", "5"

	checkServiceCases(t, map[string]serviceCase{
		"made by this account": {
			action: raw(func(offer *tg.MessageActionStarGiftOnchainOffer) { offer.Buyer = true }), want: bought,
		},
		"settled": {
			action: raw(func(offer *tg.MessageActionStarGiftOnchainOffer) { offer.Settled = true }), want: want(OfferSettled),
		},
		"accepted after it settled": {
			action: raw(func(offer *tg.MessageActionStarGiftOnchainOffer) { offer.Settled, offer.Accepted = true, true }),
			want:   want(OfferAccepted),
		},
		"declined": {
			action: raw(func(offer *tg.MessageActionStarGiftOnchainOffer) {
				offer.Declined = true
				offer.SetBuyerRefund(9007199254740995)
			}),
			want: declined,
		},
		"canceling": {
			action: raw(func(offer *tg.MessageActionStarGiftOnchainOffer) { offer.Cancelling = true }),
			want:   want(OfferCanceling),
		},
		"canceled with a known refund of nothing": {
			action: raw(func(offer *tg.MessageActionStarGiftOnchainOffer) {
				offer.Cancelled, offer.Cancelling = true, true
				offer.SetBuyerRefund(0)
				offer.SetFine(7)
			}),
			want: canceled,
		},
		"expired with an unknown refund": {
			action: raw(func(offer *tg.MessageActionStarGiftOnchainOffer) { offer.Expired = true }), want: want(OfferExpired),
		},
		"a settled offer has no refund or fine": {
			action: raw(func(offer *tg.MessageActionStarGiftOnchainOffer) {
				offer.Settled = true
				offer.SetBuyerRefund(5)
				offer.SetFine(7)
			}),
			want: want(OfferSettled),
		},
		"a declined offer has no fine": {
			action: raw(func(offer *tg.MessageActionStarGiftOnchainOffer) {
				offer.Declined = true
				offer.SetBuyerRefund(9007199254740995)
				offer.SetFine(7)
			}),
			want: declined,
		},
		"a refund keeps its currency without an amount": {
			action: raw(func(offer *tg.MessageActionStarGiftOnchainOffer) {
				offer.Expired, offer.Amount = true, 0
				offer.SetBuyerRefund(5)
			}),
			want: freeRefund,
		},
	})
}

func TestConvertServiceMessage_SuggestedPosts(t *testing.T) {
	stars, ton := &tg.StarsAmount{Amount: 700}, &tg.StarsTonAmount{Amount: 9007199254740993}

	approved := &tg.MessageActionSuggestedPostApproval{}
	approved.SetPrice(stars)
	approved.SetScheduleDate(1700000000)

	unfunded := &tg.MessageActionSuggestedPostApproval{BalanceTooLow: true}
	unfunded.SetPrice(ton)

	rejected := &tg.MessageActionSuggestedPostApproval{Rejected: true}
	rejected.SetRejectComment("Off topic")

	checkServiceCases(t, map[string]serviceCase{
		"approved": {
			action: approved,
			want:   withPrice(ServiceAction{Action: ServiceSuggestedPostApproved, ScheduleDate: 1700000000}, 700),
		},
		"approved for free": {
			action: &tg.MessageActionSuggestedPostApproval{}, want: ServiceAction{Action: ServiceSuggestedPostApproved},
		},
		"approved without the money for it": {
			action: unfunded,
			want: withCrypto(
				ServiceAction{Action: ServiceSuggestedPostApproved, BalanceTooLow: true}, "9007199254740993"),
		},
		"rejected": {
			action: rejected, want: ServiceAction{Action: ServiceSuggestedPostRejected, Message: "Off topic"},
		},
		"paid": {
			action: &tg.MessageActionSuggestedPostSuccess{Price: stars},
			want:   withPrice(ServiceAction{Action: ServiceSuggestedPostPaid}, 700),
		},
		"refunded after the post was deleted": {
			action: &tg.MessageActionSuggestedPostRefund{}, want: ServiceAction{Action: ServiceSuggestedPostRefunded},
		},
		"refunded by the payer": {
			action: &tg.MessageActionSuggestedPostRefund{PayerInitiated: true},
			want:   ServiceAction{Action: ServiceSuggestedPostRefunded, PayerInitiated: true},
		},
	})
}

func TestConvertServiceMessage_BoostsAndWallet(t *testing.T) {
	checkServiceCases(t, map[string]serviceCase{
		"boosts": {
			action: &tg.MessageActionBoostApply{Boosts: 4}, want: ServiceAction{Action: ServiceBoostsApplied, Count: 4},
		},
		"transfer": {
			action: &tg.MessageActionGramTransfer{
				Amount: 9007199254740993, PeerAddress: "address", TransactionID: "tx", Comment: "for lunch",
				OnrampProviderName: "provider",
			},
			want: withCrypto(ServiceAction{Action: ServiceGramTransfer, OnRampProvider: "provider"}, "9007199254740993"),
		},
		"wallet connection request": {
			action: &tg.MessageActionWalletTonConnectRequest{
				Accepted: true, SessionID: 1, Expires: 2, Topic: "topic", TraceID: "trace", DappName: "app",
			},
			want: ServiceAction{Action: ServiceTonConnectRequest, State: OfferAccepted, ExpiresAt: 2, Title: "app"},
		},
		"declined connection request": {
			action: &tg.MessageActionWalletTonConnectRequest{Declined: true},
			want:   ServiceAction{Action: ServiceTonConnectRequest, State: OfferDeclined},
		},
		"unanswered connection request": {
			action: &tg.MessageActionWalletTonConnectRequest{Expires: 2},
			want:   ServiceAction{Action: ServiceTonConnectRequest, ExpiresAt: 2},
		},
		"token": {
			action: &tg.MessageActionNoPaidMessagesTokenUsed{},
			want:   ServiceAction{Action: ServiceNoPaidMessagesToken},
		},
	})
}

func TestConvertServiceMessage_Giveaways(t *testing.T) {
	checkServiceCases(t, map[string]serviceCase{
		"premium started": {
			action: &tg.MessageActionGiveawayLaunch{},
			want:   ServiceAction{Action: ServiceGiveawayStarted, Gift: GiftPremium},
		},
		"stars started": {
			action: &tg.MessageActionGiveawayLaunch{Stars: 1000},
			want:   ServiceAction{Action: ServiceGiveawayStarted, Gift: GiftStars, Stars: 1000},
		},
		"premium ended": {
			action: &tg.MessageActionGiveawayResults{WinnersCount: 10, UnclaimedCount: 2},
			want:   ServiceAction{Action: ServiceGiveawayEnded, Gift: GiftPremium, Count: 10, UnclaimedCount: 2},
		},
		"stars ended": {
			action: &tg.MessageActionGiveawayResults{Stars: true, WinnersCount: 5},
			want:   ServiceAction{Action: ServiceGiveawayEnded, Gift: GiftStars, Count: 5},
		},
		"stars prize": {
			action: &tg.MessageActionPrizeStars{Stars: 100, BoostPeer: &tg.PeerChannel{ChannelID: 9}, Unclaimed: true},
			want: ServiceAction{
				Action: ServiceGiveawayPrize, Gift: GiftStars, Stars: 100, Chat: channelRefTo(9), Unclaimed: true,
			},
		},
		"premium code prize does not say who claimed it": {
			action: &tg.MessageActionGiftCode{
				ViaGiveaway: true, Unclaimed: true, Days: 90, BoostPeer: &tg.PeerChannel{ChannelID: 9},
			},
			want: ServiceAction{Action: ServiceGiveawayPrize, Gift: GiftPremiumCode, Days: 90, Chat: channelRefTo(9)},
		},
	})
}

func TestConvertServiceMessage_PaymentsAndAppearance(t *testing.T) {
	checkServiceCases(t, map[string]serviceCase{
		"payment": {
			action: &tg.MessageActionPaymentSent{Currency: "USD", TotalAmount: 145},
			want:   ServiceAction{Action: ServicePaymentSent, Amount: 145, Currency: "USD"},
		},
		"first recurring payment": {
			action: &tg.MessageActionPaymentSent{Currency: "XTR", TotalAmount: 10, RecurringInit: true},
			want:   withPrice(ServiceAction{Action: ServicePaymentSent, Recurring: true}, 10),
		},
		"payment received": {
			action: &tg.MessageActionPaymentSentMe{Currency: "XTR", TotalAmount: 10, RecurringUsed: true},
			want:   withPrice(ServiceAction{Action: ServicePaymentSent, Recurring: true}, 10),
		},
		"refund": {
			action: &tg.MessageActionPaymentRefunded{Peer: &tg.PeerUser{UserID: 8}, Currency: "XTR", TotalAmount: 10},
			want:   withPrice(ServiceAction{Action: ServicePaymentRefunded, Users: []PeerRef{userRefTo(8)}}, 10),
		},
		"paid messages refund": {
			action: &tg.MessageActionPaidMessagesRefunded{Count: 3, Stars: 30},
			want:   withPrice(ServiceAction{Action: ServicePaymentRefunded, Count: 3}, 30),
		},
		"message price": {
			action: &tg.MessageActionPaidMessagesPrice{Stars: 10, BroadcastMessagesAllowed: true},
			want:   withPrice(ServiceAction{Action: ServiceMessagePriceChanged, DirectMessages: true}, 10),
		},
		"free messages": {
			action: &tg.MessageActionPaidMessagesPrice{}, want: ServiceAction{Action: ServiceMessagePriceChanged},
		},
		"theme": {
			action: &tg.MessageActionSetChatTheme{Theme: &tg.ChatTheme{Emoticon: "🎄"}},
			want:   ServiceAction{Action: ServiceThemeChanged, Theme: "🎄"},
		},
		"theme of a collectible": {
			action: &tg.MessageActionSetChatTheme{Theme: &tg.ChatThemeUniqueGift{Gift: collectible()}},
			want:   ServiceAction{Action: ServiceThemeChanged, Title: "Plush Pepe", Number: 12},
		},
		"wallpaper": {
			action: &tg.MessageActionSetChatWallPaper{ForBoth: true, Wallpaper: &tg.WallPaperNoFile{ID: 1}},
			want:   ServiceAction{Action: ServiceWallpaperChanged, ForBoth: true},
		},
	})
}

func TestExtractMessages_NamesTheGiver(t *testing.T) {
	gift := serviceMessage(3, &tg.MessageActionStarGift{
		Gift: &tg.StarGift{Stars: 50}, FromID: &tg.PeerUser{UserID: 8}, Peer: &tg.PeerChannel{ChannelID: 9},
	})

	msgs, _ := extractMessages(&tg.MessagesMessages{
		Messages: []tg.MessageClass{gift},
		Users:    []tg.UserClass{&tg.User{ID: 8, FirstName: "Bob"}},
		Chats:    []tg.ChatClass{&tg.Channel{ID: 9, Title: "Team"}},
	}, InputPeer{Type: PeerUser, ID: 5})

	service := msgs[0].Service
	if service.GiftFrom.Name != "Bob" || service.Users[0].Name != "Team" {
		t.Errorf("service = %+v, want a gift from Bob to Team", service)
	}
}

func giftFamilyActions() []tg.MessageActionClass {
	regular := func() *tg.StarGift { return &tg.StarGift{} }

	return []tg.MessageActionClass{
		&tg.MessageActionGiftPremium{},
		&tg.MessageActionGiftStars{},
		&tg.MessageActionGiftTon{},
		&tg.MessageActionGiftCode{},
		&tg.MessageActionGiftCode{ViaGiveaway: true},
		&tg.MessageActionStarGift{Gift: regular()},
		&tg.MessageActionStarGiftUnique{Gift: collectible()},
		&tg.MessageActionStarGiftPurchaseOffer{Gift: collectible()},
		&tg.MessageActionStarGiftPurchaseOfferDeclined{Gift: collectible()},
		&tg.MessageActionStarGiftOnchainOffer{Gift: collectible()},
		&tg.MessageActionSuggestedPostApproval{},
		&tg.MessageActionSuggestedPostApproval{Rejected: true},
		&tg.MessageActionSuggestedPostSuccess{},
		&tg.MessageActionSuggestedPostRefund{},
		&tg.MessageActionBoostApply{},
		&tg.MessageActionGramTransfer{},
		&tg.MessageActionWalletTonConnectRequest{},
		&tg.MessageActionNoPaidMessagesTokenUsed{},
		&tg.MessageActionGiveawayLaunch{},
		&tg.MessageActionGiveawayResults{},
		&tg.MessageActionPrizeStars{},
		&tg.MessageActionPaymentSent{},
		&tg.MessageActionPaymentSentMe{},
		&tg.MessageActionPaymentRefunded{},
		&tg.MessageActionPaidMessagesRefunded{},
		&tg.MessageActionPaidMessagesPrice{},
		&tg.MessageActionSetChatTheme{Theme: &tg.ChatTheme{}},
		&tg.MessageActionSetChatTheme{Theme: &tg.ChatThemeUniqueGift{Gift: collectible()}},
		&tg.MessageActionSetChatWallPaper{Wallpaper: &tg.WallPaper{}},
	}
}

// markStrings puts a marker naming its field into every string and byte slice
// reachable from value.
func markStrings(value reflect.Value, path string, markers map[string]string) {
	switch value.Kind() { //nolint:exhaustive // numbers, flags and peers carry no text
	case reflect.Pointer, reflect.Interface:
		if !value.IsNil() {
			markStrings(value.Elem(), path, markers)
		}
	case reflect.Struct:
		for idx := range value.NumField() {
			markStrings(value.Field(idx), path+"."+value.Type().Field(idx).Name, markers)
		}
	case reflect.String:
		value.SetString("<" + path + ">")
		markers[path] = value.String()
	case reflect.Uint32: // bin.Fields: getters return only what the flags mark as present
		value.SetUint(math.MaxUint32)
	case reflect.Slice:
		if value.Type().Elem().Kind() == reflect.Uint8 {
			value.SetBytes([]byte("<" + path + ">"))
			markers[path] = string(value.Bytes())
		}
	default:
	}
}

func leaks(text, marker string) bool {
	return strings.Contains(text, marker) ||
		strings.Contains(text, base64.StdEncoding.EncodeToString([]byte(marker)))
}

// A gift code's slug redeems the subscription, and a received payment carries
// the payer's address: a field is public only once it is on this list.
func TestConvertServiceMessage_SurfacesNoOtherSourceText(t *testing.T) {
	public := []string{
		".Currency", ".CryptoCurrency", ".Message.Text", ".Theme.Emoticon", ".Gift.Title", ".Theme.Gift.Title",
		".RejectComment", ".OnrampProviderName", ".DappName",
	}
	secrets := map[string]bool{
		".Slug": false, ".Payload": false, ".Info.Phone": false, ".Charge.ID": false, ".Charge.ProviderChargeID": false,
		".TransactionID": false, ".InvoiceSlug": false, ".PrepaidUpgradeHash": false,
		".OfferAddress": false, ".PeerAddress": false, ".Comment": false, ".Topic": false, ".TraceID": false,
	}

	for _, action := range giftFamilyActions() {
		markers := map[string]string{}
		markStrings(reflect.ValueOf(action), "", markers)

		converted := convertServiceMessage(serviceMessage(3, action))
		if converted.Service.Action == ServiceOther {
			t.Errorf("%s is not mapped", action.TypeName())
		}

		out, err := json.Marshal(converted)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}

		// The JSON encoder escapes the marker's angle brackets.
		text := strings.NewReplacer(`\u003c`, "<", `\u003e`, ">").Replace(string(out))

		for path, marker := range markers {
			if _, known := secrets[path]; known {
				secrets[path] = true
			}

			if !slices.Contains(public, path) && leaks(text, marker) {
				t.Errorf("%s surfaces %s: %s", action.TypeName(), path, text)
			}
		}
	}

	for path, marked := range secrets {
		if !marked {
			t.Errorf("no action had %s to mark, so nothing checks it", path)
		}
	}
}
