package channel

import "github.com/cristiangirlea/adanext-ada/memory"

const (
	HoldReply        = "Delegation is on hold in this chat: Ada will not start hrn runs until you send /release."
	AlreadyHeldReply = "Delegation is already on hold in this chat. Send /release to allow it."
	ReleaseReply     = "Delegation is released: Ada may start hrn runs again, as your settings allow."
	NotHeldReply     = "Delegation was not on hold."
)

// HoldCommand answers /hold and /release for one user's chat; ok is false for any other text.
func HoldCommand(store *memory.Store, user, channel, chat, text string) (reply string, ok bool, err error) {
	if text != "/hold" && text != "/release" {
		return "", false, nil
	}
	hold := text == "/hold"
	changed, err := store.SetDelegationHold(user, channel, chat, hold)
	switch {
	case err != nil:
		return "", true, err
	case hold && changed:
		return HoldReply, true, nil
	case hold:
		return AlreadyHeldReply, true, nil
	case changed:
		return ReleaseReply, true, nil
	}
	return NotHeldReply, true, nil
}
