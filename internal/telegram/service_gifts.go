package telegram

import (
	"cmp"
	"strconv"

	"github.com/gotd/td/tg"
)

// Kinds of gift or prize a service message reports in ServiceAction.Gift.
const (
	GiftPremium     = "premium"
	GiftPremiumCode = "premium_code"
	GiftStars       = "stars"
	GiftTon         = "ton"
	GiftStarGift    = "star_gift"
	GiftCollectible = "collectible"
)

// How a gift came about when it was not simply given, in ServiceAction.Origin.
const (
	GiftOriginAuction        = "auction"
	GiftOriginBlockchain     = "blockchain"
	GiftOriginCraft          = "craft"
	GiftOriginOffer          = "offer"
	GiftOriginPrepaidUpgrade = "prepaid_upgrade"
	GiftOriginResale         = "resale"
	GiftOriginTransfer       = "transfer"
	GiftOriginUpgrade        = "upgrade"
)

// What became of an offer to buy a collectible, in ServiceAction.State.
const (
	OfferAccepted = "accepted"
	OfferDeclined = "declined"
	OfferExpired  = "expired"
)

// ServiceOfferStates returns every value ServiceAction.State can carry.
func ServiceOfferStates() []string {
	return []string{OfferAccepted, OfferDeclined, OfferExpired}
}

// ServiceGiftKinds returns every value ServiceAction.Gift can carry.
func ServiceGiftKinds() []string {
	return []string{GiftPremium, GiftPremiumCode, GiftStars, GiftTon, GiftStarGift, GiftCollectible}
}

// ServiceGiftOrigins returns every value ServiceAction.Origin can carry.
func ServiceGiftOrigins() []string {
	return []string{
		GiftOriginAuction, GiftOriginBlockchain, GiftOriginCraft, GiftOriginOffer,
		GiftOriginPrepaidUpgrade, GiftOriginResale, GiftOriginTransfer, GiftOriginUpgrade,
	}
}

const (
	currencyStars = "XTR"
	currencyTon   = "TON"
)

func giftFamilyAction(action tg.MessageActionClass) *ServiceAction {
	return cmp.Or(
		giftAction(action), offerAction(action), suggestedPostAction(action), giveawayAction(action),
		paymentAction(action), appearanceAction(action), boostAction(action), walletAction(action),
	)
}

func giftAction(action tg.MessageActionClass) *ServiceAction {
	switch typed := action.(type) {
	case *tg.MessageActionGiftPremium:
		gift := &ServiceAction{Action: ServiceGift, Gift: GiftPremium, Days: typed.Days, Message: typed.Message.Text}
		gift.setPrice(typed.Amount, typed.Currency)
		gift.setCrypto(typed.CryptoAmount, typed.CryptoCurrency)

		return gift
	case *tg.MessageActionGiftCode:
		return giftCodeAction(typed)
	case *tg.MessageActionGiftStars:
		gift := &ServiceAction{Action: ServiceGift, Gift: GiftStars, Stars: typed.Stars}
		gift.setPrice(typed.Amount, typed.Currency)
		gift.setCrypto(typed.CryptoAmount, typed.CryptoCurrency)

		return gift
	case *tg.MessageActionGiftTon:
		gift := &ServiceAction{Action: ServiceGift, Gift: GiftTon}
		gift.setPrice(typed.Amount, typed.Currency)
		gift.setCrypto(typed.CryptoAmount, typed.CryptoCurrency)

		return gift
	case *tg.MessageActionStarGift:
		return starGiftAction(typed)
	case *tg.MessageActionStarGiftUnique:
		return collectibleGiftAction(typed)
	default:
		return nil
	}
}

// giftCodeAction leaves out the slug, which redeems the subscription, and the
// unclaimed flag, which Telegram's documentation and TDLib explain differently.
func giftCodeAction(raw *tg.MessageActionGiftCode) *ServiceAction {
	gift := &ServiceAction{
		Action: ServiceGift, Gift: GiftPremiumCode, Days: raw.Days, Chat: peerRefTo(raw.BoostPeer),
		Message: raw.Message.Text,
	}
	if raw.ViaGiveaway {
		gift.Action = ServiceGiveawayPrize
	}

	gift.setPrice(raw.Amount, raw.Currency)
	gift.setCrypto(raw.CryptoAmount, raw.CryptoCurrency)

	return gift
}

func starGiftAction(raw *tg.MessageActionStarGift) *ServiceAction {
	gift := &ServiceAction{
		Action: ServiceGift, GiftFrom: peerRefTo(raw.FromID), Users: firstPeer(raw.ToID, raw.Peer),
		Message: raw.Message.Text, Refunded: raw.Refunded,
	}
	gift.setGift(raw.Gift)

	if raw.GiftNum != 0 {
		gift.Number = raw.GiftNum
	}

	switch {
	case raw.PrepaidUpgrade:
		gift.Origin = GiftOriginPrepaidUpgrade
	case raw.AuctionAcquired:
		gift.Origin = GiftOriginAuction
	}

	gift.setPrice(starGiftPrice(raw), currencyStars)

	return gift
}

// starGiftPrice is what the sender paid, counted the way Telegram Desktop does.
// Telegram's documentation describes PrepaidUpgrade and UpgradeSeparate the
// other way round; TDLib and Telegram Desktop agree on this reading.
func starGiftPrice(raw *tg.MessageActionStarGift) int64 {
	if raw.PrepaidUpgrade {
		return raw.UpgradeStars
	}

	regular, ok := raw.Gift.(*tg.StarGift)
	if !ok {
		return 0
	}

	if raw.UpgradeSeparate {
		return regular.Stars
	}

	return regular.Stars + raw.UpgradeStars
}

func collectibleGiftAction(raw *tg.MessageActionStarGiftUnique) *ServiceAction {
	gift := &ServiceAction{
		Action: ServiceGift, Origin: collectibleOrigin(raw), GiftFrom: peerRefTo(raw.FromID),
		Users: firstPeer(raw.Peer), Message: raw.Message.Text, Refunded: raw.Refunded,
	}
	gift.setGift(raw.Gift)
	gift.setStarsAmount(raw.ResaleAmount)

	return gift
}

// collectibleOrigin picks one origin when several flags are set, in TDLib's
// order. A purchase on the blockchain, which TDLib names separately, is
// GiftOriginBlockchain with a price.
func collectibleOrigin(raw *tg.MessageActionStarGiftUnique) string {
	switch {
	case raw.Craft:
		return GiftOriginCraft
	case raw.Assigned:
		return GiftOriginBlockchain
	case raw.FromOffer:
		return GiftOriginOffer
	case raw.PrepaidUpgrade:
		return GiftOriginPrepaidUpgrade
	case raw.ResaleAmount != nil:
		return GiftOriginResale
	case raw.Upgrade:
		return GiftOriginUpgrade
	default:
		return GiftOriginTransfer
	}
}

func offerAction(action tg.MessageActionClass) *ServiceAction {
	var offer *ServiceAction

	switch typed := action.(type) {
	case *tg.MessageActionStarGiftPurchaseOffer:
		offer = &ServiceAction{Action: ServiceGiftOffer, ExpiresAt: typed.ExpiresAt}
		offer.setGift(typed.Gift)
		offer.setStarsAmount(typed.Price)

		switch {
		case typed.Accepted:
			offer.State = OfferAccepted
		case typed.Declined:
			offer.State = OfferDeclined
		}
	case *tg.MessageActionStarGiftPurchaseOfferDeclined:
		offer = &ServiceAction{Action: ServiceGiftOfferDeclined, State: OfferDeclined}
		offer.setGift(typed.Gift)
		offer.setStarsAmount(typed.Price)

		if typed.Expired {
			offer.State = OfferExpired
		}
	case *tg.MessageActionStarGiftOnchainOffer:
		// Telegram's API reference describes no field of this one, so the amount,
		// whose unit is not in the message, and the state flags are left out.
		offer = &ServiceAction{Action: ServiceGiftOnchainOffer}
		offer.setGift(typed.Gift)
	}

	return offer
}

func suggestedPostAction(action tg.MessageActionClass) *ServiceAction {
	var post *ServiceAction

	switch typed := action.(type) {
	case *tg.MessageActionSuggestedPostApproval:
		post = &ServiceAction{
			Action: ServiceSuggestedPostApproved, ScheduleDate: typed.ScheduleDate, BalanceTooLow: typed.BalanceTooLow,
			Message: typed.RejectComment,
		}
		if typed.Rejected {
			post.Action = ServiceSuggestedPostRejected
		}

		post.setStarsAmount(typed.Price)
	case *tg.MessageActionSuggestedPostSuccess:
		post = &ServiceAction{Action: ServiceSuggestedPostPaid}
		post.setStarsAmount(typed.Price)
	case *tg.MessageActionSuggestedPostRefund:
		post = &ServiceAction{Action: ServiceSuggestedPostRefunded, PayerInitiated: typed.PayerInitiated}
	}

	return post
}

func giveawayAction(action tg.MessageActionClass) *ServiceAction {
	switch typed := action.(type) {
	case *tg.MessageActionGiveawayLaunch:
		return &ServiceAction{
			Action: ServiceGiveawayStarted, Gift: giveawayPrizeKind(typed.Stars != 0), Stars: typed.Stars,
		}
	case *tg.MessageActionGiveawayResults:
		return &ServiceAction{
			Action: ServiceGiveawayEnded, Gift: giveawayPrizeKind(typed.Stars),
			Count: typed.WinnersCount, UnclaimedCount: typed.UnclaimedCount,
		}
	case *tg.MessageActionPrizeStars:
		return &ServiceAction{
			Action: ServiceGiveawayPrize, Gift: GiftStars, Stars: typed.Stars, Chat: peerRefTo(typed.BoostPeer),
			Unclaimed: typed.Unclaimed,
		}
	default:
		return nil
	}
}

func giveawayPrizeKind(stars bool) string {
	if stars {
		return GiftStars
	}

	return GiftPremium
}

func paymentAction(action tg.MessageActionClass) *ServiceAction {
	var payment *ServiceAction

	switch typed := action.(type) {
	case *tg.MessageActionPaymentSent:
		payment = &ServiceAction{Action: ServicePaymentSent, Recurring: typed.RecurringInit || typed.RecurringUsed}
		payment.setPrice(typed.TotalAmount, typed.Currency)
	case *tg.MessageActionPaymentSentMe:
		payment = &ServiceAction{Action: ServicePaymentSent, Recurring: typed.RecurringInit || typed.RecurringUsed}
		payment.setPrice(typed.TotalAmount, typed.Currency)
	case *tg.MessageActionPaymentRefunded:
		payment = &ServiceAction{Action: ServicePaymentRefunded, Users: firstPeer(typed.Peer)}
		payment.setPrice(typed.TotalAmount, typed.Currency)
	case *tg.MessageActionPaidMessagesRefunded:
		payment = &ServiceAction{Action: ServicePaymentRefunded, Count: typed.Count}
		payment.setPrice(typed.Stars, currencyStars)
	case *tg.MessageActionPaidMessagesPrice:
		payment = &ServiceAction{Action: ServiceMessagePriceChanged, DirectMessages: typed.BroadcastMessagesAllowed}
		payment.setPrice(typed.Stars, currencyStars)
	}

	return payment
}

func appearanceAction(action tg.MessageActionClass) *ServiceAction {
	switch typed := action.(type) {
	case *tg.MessageActionSetChatTheme:
		changed := &ServiceAction{Action: ServiceThemeChanged}

		switch theme := typed.Theme.(type) {
		case *tg.ChatTheme:
			changed.Theme = theme.Emoticon
		case *tg.ChatThemeUniqueGift:
			changed.setGift(theme.Gift)
			changed.Gift = ""
		}

		return changed
	case *tg.MessageActionSetChatWallPaper:
		return &ServiceAction{Action: ServiceWallpaperChanged, ForBoth: typed.ForBoth}
	default:
		return nil
	}
}

func boostAction(action tg.MessageActionClass) *ServiceAction {
	if boost, ok := action.(*tg.MessageActionBoostApply); ok {
		return &ServiceAction{Action: ServiceBoostsApplied, Count: boost.Boosts}
	}

	return nil
}

// walletAction gives names only: Telegram's API reference describes no field
// of the first two, and the third has none.
func walletAction(action tg.MessageActionClass) *ServiceAction {
	switch action.(type) {
	case *tg.MessageActionGramTransfer:
		return &ServiceAction{Action: ServiceGramTransfer}
	case *tg.MessageActionWalletTonConnectRequest:
		return &ServiceAction{Action: ServiceTonConnectRequest}
	case *tg.MessageActionNoPaidMessagesTokenUsed:
		return &ServiceAction{Action: ServiceNoPaidMessagesToken}
	default:
		return nil
	}
}

func (a *ServiceAction) setGift(gift tg.StarGiftClass) {
	switch typed := gift.(type) {
	case *tg.StarGift:
		a.Gift, a.Title = GiftStarGift, typed.Title
	case *tg.StarGiftUnique:
		a.Gift, a.Title, a.Number = GiftCollectible, typed.Title, typed.Num
	}
}

func (a *ServiceAction) setPrice(amount int64, currency string) {
	if amount != 0 {
		a.Amount, a.Currency = amount, currency
	}
}

func (a *ServiceAction) setStarsAmount(raw tg.StarsAmountClass) {
	switch typed := raw.(type) {
	case *tg.StarsAmount:
		a.setPrice(typed.Amount, currencyStars)
	case *tg.StarsTonAmount:
		a.setCrypto(typed.Amount, currencyTon)
	}
}

func (a *ServiceAction) setCrypto(amount int64, currency string) {
	if amount != 0 {
		a.CryptoAmount, a.CryptoCurrency = strconv.FormatInt(amount, 10), currency
	}
}

func peerRefTo(raw tg.PeerClass) *PeerRef {
	if raw == nil {
		return nil
	}

	return &PeerRef{Peer: extractPeerID(raw)}
}

// firstPeer returns the first peer Telegram set, as a list for ServiceAction.Users.
func firstPeer(candidates ...tg.PeerClass) []PeerRef {
	for _, candidate := range candidates {
		if ref := peerRefTo(candidate); ref != nil {
			return []PeerRef{*ref}
		}
	}

	return nil
}
