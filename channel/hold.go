package channel

import "github.com/cristiangirlea/adanext-ada/memory"

const (
	HoldReply        = "Delegation is on hold in this chat: Ada will not start hrn runs until you send /release."
	AlreadyHeldReply = "Delegation is already on hold in this chat. Send /release to allow it."
	ReleaseReply     = "Delegation is released: Ada may start hrn runs again, as your settings allow."
	NotHeldReply     = "Delegation was not on hold."
	HoldFailedReply  = "Ada could not change the delegation hold for this chat. The error is in Ada's log."
)

// HoldCommand answers /hold and /release for one user's chat; ok is false for any other text.
// A replayed command was already applied before a restart, so it answers from the state it left.
func HoldCommand(store *memory.Store, user, channel, chat, text string, replay bool) (reply string, ok bool, err error) {
	if text != "/hold" && text != "/release" {
		return "", false, nil
	}
	hold := text == "/hold"
	changed, err := store.SetDelegationHold(user, channel, chat, hold)
	switch {
	case err != nil:
		return "", true, err
	case hold && (changed || replay):
		return HoldReply, true, nil
	case hold:
		return AlreadyHeldReply, true, nil
	case changed || replay:
		return ReleaseReply, true, nil
	}
	return NotHeldReply, true, nil
}
