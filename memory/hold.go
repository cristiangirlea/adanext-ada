package memory

import (
	"errors"
	"fmt"
	"os"
	"time"
)

const holdsFile = "holds.json"

// Holds outlive sessions: a new session or a restart must not lift one, only the person can.
func holdKey(user, channel, chat string) (string, error) {
	if !ValidIdentity(user) || !ValidIdentity(channel) || !ValidIdentity(chat) {
		return "", fmt.Errorf("invalid hold owner: expected 1..128 bytes without controls")
	}
	return user + "\x00" + channel + "\x00" + chat, nil
}

func (s *Store) holds() (map[string]time.Time, error) {
	holds := map[string]time.Time{}
	if err := readJSON(s.root, holdsFile, &holds); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if holds == nil {
		return nil, fmt.Errorf("invalid %s: expected an object", holdsFile)
	}
	return holds, nil
}

// SetDelegationHold puts delegation on hold in one user's chat, or lifts the
// hold, and reports whether that changed anything. Only the session writer may.
func (s *Store) SetDelegationHold(user, channel, chat string, held bool) (bool, error) {
	key, err := holdKey(user, channel, chat)
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessionLock == nil {
		return false, errWriterRequired
	}
	holds, err := s.holds()
	if err != nil {
		return false, err
	}
	if _, was := holds[key]; was == held {
		return false, nil
	}
	if held {
		holds[key] = time.Now().UTC()
	} else {
		delete(holds, key)
	}
	return true, s.writeJSON(holdsFile, holds)
}

// DelegationHeld reports whether delegation is on hold in one user's chat.
func (s *Store) DelegationHeld(user, channel, chat string) (bool, error) {
	key, err := holdKey(user, channel, chat)
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	holds, err := s.holds()
	if err != nil {
		return false, err
	}
	_, held := holds[key]
	return held, nil
}
