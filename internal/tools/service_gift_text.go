package tools

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
)

func giftKindNames() map[string]string {
	return map[string]string{
		telegram.GiftPremium:     "Telegram Premium",
		telegram.GiftPremiumCode: "Telegram Premium code",
		telegram.GiftStars:       "Telegram Stars",
		telegram.GiftTon:         "cryptocurrency",
		telegram.GiftStarGift:    "star gift",
		telegram.GiftCollectible: "collectible",
	}
}

func giftFamily(action string) bool {
	switch action {
	case telegram.ServiceGift, telegram.ServiceGiveawayStarted, telegram.ServiceGiveawayEnded,
		telegram.ServiceGiveawayPrize, telegram.ServicePaymentSent, telegram.ServicePaymentRefunded,
		telegram.ServiceMessagePriceChanged, telegram.ServiceThemeChanged, telegram.ServiceWallpaperChanged,
		telegram.ServiceGiftOffer, telegram.ServiceGiftOfferDeclined, telegram.ServiceGiftOnchainOffer,
		telegram.ServiceSuggestedPostApproved, telegram.ServiceSuggestedPostRejected,
		telegram.ServiceSuggestedPostPaid, telegram.ServiceSuggestedPostRefunded,
		telegram.ServiceBoostsApplied, telegram.ServiceGramTransfer, telegram.ServiceTonConnectRequest:
		return true
	default:
		return false
	}
}

func giftFamilyText(phrase string, action *telegram.ServiceAction) string {
	words := []string{phrase}

	if action.Gift != "" {
		words = append(words, giftKindNames()[action.Gift])
	}

	if action.Title != "" {
		words = append(words, giftTitle(action))
	}

	if action.Number != 0 {
		words = append(words, fmt.Sprintf("#%d", action.Number))
	}

	if action.GiftFrom != nil {
		words = append(words, "from", servicePeer(action.GiftFrom))
	}

	if len(action.Users) > 0 {
		preposition := "to"
		if action.Action == telegram.ServicePaymentRefunded {
			preposition = "by"
		}

		words = append(words, preposition, servicePeers(action.Users))
	}

	text := strings.Join(words, " ")

	details := append(giftDetails(action), priceDetails(action)...)
	details = append(details, settingDetails(action)...)
	details = append(details, offerDetails(action)...)
	details = append(details, blockchainDetails(action)...)
	details = append(details, suggestedPostDetails(action)...)

	// The words of a person come last, so they cannot pass for a detail after them.
	if action.Message != "" {
		details = append(details, `"`+singleLine(action.Message)+`"`)
	}

	if len(details) > 0 {
		text += " (" + strings.Join(details, ", ") + ")"
	}

	return text
}

func giftTitle(action *telegram.ServiceAction) string {
	title := `"` + singleLine(action.Title) + `"`
	if action.Action == telegram.ServiceTonConnectRequest {
		return "from " + title
	}

	return title
}

func giftDetails(action *telegram.ServiceAction) []string {
	var details []string

	if action.Origin != "" {
		details = append(details, strings.ReplaceAll(action.Origin, "_", " "))
	}

	if action.Refunded {
		details = append(details, "refunded")
	}

	if action.Stars != 0 {
		details = append(details, fmt.Sprintf("%d Stars", action.Stars))
	}

	if action.Days != 0 {
		details = append(details, fmt.Sprintf("%d days", action.Days))
	}

	if action.Action == telegram.ServiceGiveawayEnded {
		details = append(details, fmt.Sprintf("%d winners", action.Count), fmt.Sprintf("%d unclaimed", action.UnclaimedCount))
	}

	if action.Unclaimed {
		details = append(details, "no winner, returned")
	}

	if action.Chat != nil {
		details = append(details, "boosts "+servicePeer(action.Chat))
	}

	return details
}

func priceDetails(action *telegram.ServiceAction) []string {
	var details []string

	prefix := ""

	switch action.Action {
	case telegram.ServiceGiftOffer, telegram.ServiceGiftOfferDeclined, telegram.ServiceGiftOnchainOffer:
		prefix = "offered "
	default:
		if action.Gift != "" {
			prefix = "paid "
		}
	}

	if action.CryptoAmount != "" {
		text := smallestUnits(action.CryptoAmount, action.CryptoCurrency)
		if action.Gift != telegram.GiftTon {
			text = prefix + text
		}

		details = append(details, text)
	}

	// A cryptocurrency gift is the crypto amount itself; its price is an equivalent.
	if action.Gift == telegram.GiftTon {
		prefix = "worth "
	}

	if action.Amount != 0 {
		details = append(details, prefix+moneyText(action.Amount, action.Currency))
	}

	return details
}

func settingDetails(action *telegram.ServiceAction) []string {
	var details []string

	switch action.Action {
	case telegram.ServicePaymentRefunded:
		if action.Count != 0 {
			details = append(details, fmt.Sprintf("%d messages", action.Count))
		}
	case telegram.ServiceBoostsApplied:
		details = append(details, fmt.Sprintf("%d boosts", action.Count))
	case telegram.ServiceMessagePriceChanged:
		details = append(details, noPriceDetails(action)...)
	case telegram.ServiceThemeChanged:
		details = append(details, themeDetails(action)...)
	}

	if action.Recurring {
		details = append(details, "recurring")
	}

	if action.DirectMessages {
		details = append(details, "direct messages on")
	}

	if action.ForBoth {
		details = append(details, "for both sides")
	}

	return details
}

func offerDetails(action *telegram.ServiceAction) []string {
	var details []string

	if action.FeeBasisPoints != 0 {
		details = append(details, fmt.Sprintf("plus a fee of %d basis points", action.FeeBasisPoints))
	}

	switch {
	case action.State != "":
		details = append(details, action.State)
	case action.ExpiresAt != 0:
		details = append(details, "expires "+formatTimestamp(action.ExpiresAt))
	}

	return details
}

func blockchainDetails(action *telegram.ServiceAction) []string {
	var details []string

	if action.Buyer {
		details = append(details, "made by this account")
	}

	if action.CryptoRefund != "" {
		details = append(details, "refund "+smallestUnits(action.CryptoRefund, action.CryptoCurrency))
	}

	if action.CryptoFine != "" {
		details = append(details, "fine "+smallestUnits(action.CryptoFine, action.CryptoCurrency))
	}

	if action.OnRampProvider != "" {
		details = append(details, `on-ramp deposit through "`+singleLine(action.OnRampProvider)+`"`)
	}

	return details
}

func suggestedPostDetails(action *telegram.ServiceAction) []string {
	var details []string

	if action.ScheduleDate != 0 {
		details = append(details, "scheduled for "+formatTimestamp(action.ScheduleDate))
	}

	if action.BalanceTooLow {
		details = append(details, "not published: the user's balance is too low")
	}

	if action.Action == telegram.ServiceSuggestedPostRefunded {
		if action.PayerInitiated {
			return append(details, "the payer took the Stars back")
		}

		return append(details, "the post was deleted too early")
	}

	return details
}

// noPriceDetails cannot tell a supergroup whose messages became free from a
// channel that turned direct messages off: Telegram sends both the same way.
func noPriceDetails(action *telegram.ServiceAction) []string {
	switch {
	case action.Amount != 0:
		return nil
	case action.DirectMessages:
		return []string{"free"}
	default:
		return []string{"none: messages are free, or the channel turned direct messages off"}
	}
}

func themeDetails(action *telegram.ServiceAction) []string {
	switch {
	case action.Theme != "":
		return []string{singleLine(action.Theme)}
	case action.Title == "":
		return []string{"default"}
	default:
		return nil
	}
}

func moneyText(amount int64, currency string) string {
	if currency == "XTR" {
		return fmt.Sprintf("%d Stars", amount)
	}

	return smallestUnits(strconv.FormatInt(amount, 10), currency)
}

// smallestUnits leaves the amount unscaled: how many decimals a currency has
// differs by currency and is not in the message.
func smallestUnits(amount, currency string) string {
	return amount + " in the smallest unit of " + singleLine(currency)
}
