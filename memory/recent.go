package memory

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"hash"
	"io"
	"os"
	"time"

	"github.com/cristiangirlea/adanext-ada/provider"
)

const (
	recentSessionLimit = 64
	recentMetaBytes    = 4096
)

// Only the session writer uses these hints, under Store.mu. Drop everything
// on unlock. Neither file names nor timestamps establish a cache hit.
type recentSessions struct {
	metadata map[string]cachedMetadata
	history  map[string]historyPrefix
	buf      bytes.Buffer
}

type cachedMetadata struct {
	path    string
	sum     [sha256.Size]byte
	session Session
}

// openMetadata returns borrowed metadata. Reopen every file, including other
// users' files, so an unreadable or replaced entry can't silently disappear.
func (s *Store) openMetadata(id string) (Session, error) {
	c := &s.recent
	old, ok := c.metadata[id]
	if !ok {
		if len(c.metadata) >= recentSessionLimit {
			return s.get(id)
		}
		if !ValidSessionID(id) {
			return Session{}, fmt.Errorf("invalid session id")
		}
		old.path = sessionPath(id, "meta.json")
	}
	f, err := s.root.Open(old.path)
	if err != nil {
		return decodeSession(id, nil, err)
	}
	c.buf.Reset()
	_, err = c.buf.ReadFrom(f)
	f.Close()
	data := c.buf.Bytes()
	if c.buf.Cap() > 2*recentMetaBytes {
		c.buf = bytes.Buffer{}
	}
	if err != nil || len(data) > recentMetaBytes {
		return decodeSession(id, data, err)
	}
	sum := sha256.Sum256(data)
	if ok && old.sum == sum {
		return old.session, nil
	}
	session, err := decodeSession(id, data, nil)
	if err == nil {
		if c.metadata == nil {
			c.metadata = make(map[string]cachedMetadata)
		}
		c.metadata[id] = cachedMetadata{old.path, sum, session}
	}
	return session, err
}

// A checkpoint covers only complete lines decoded at or before updated.
// The next scan still reads every byte, but can skip decoding that prefix.
type historyPrefix struct {
	lines   int
	offset  int64
	sum     [sha256.Size]byte
	updated time.Time
}

type historyScan struct {
	prefix, previous, block, turn historyPrefix
	digest                        hash.Hash
	first, lines                  int
	offset                        int64
}

func (h *historyScan) begin(f *os.File, updated time.Time) error {
	h.digest = sha256.New()
	p := h.prefix
	if p.offset == 0 || updated.Before(p.updated) {
		return nil
	}
	_, err := io.CopyN(h.digest, f, p.offset)
	var sum [sha256.Size]byte
	h.digest.Sum(sum[:0])
	if err == nil && sum == p.sum {
		h.first, h.lines, h.offset = p.lines, p.lines, p.offset
		return nil
	}
	if err != nil && err != io.EOF {
		return err
	}
	h.digest.Reset()
	_, err = f.Seek(0, io.SeekStart)
	return err
}

// Checkpoint at block boundaries so the last full block and the block
// containing the latest user text are always available, even for long turns.
func (h *historyScan) add(i int, line []byte, msg provider.Message) {
	if i%DefaultHistory == 0 {
		h.previous = h.block
		h.block = historyPrefix{lines: i, offset: h.offset}
		h.digest.Sum(h.block.sum[:0])
	}
	if startsTurn(msg) {
		h.turn = h.block
	}
	h.digest.Write(line)
	h.offset += int64(len(line))
	h.lines++
}

func (c *recentSessions) remember(session Session, h *historyScan) {
	p := h.block
	if h.lines-p.lines < DefaultHistory {
		p = h.previous
	}
	if h.turn.lines < p.lines {
		p = h.turn
	}
	if p.offset == 0 {
		delete(c.history, session.ID)
		return
	}
	if c.history == nil {
		c.history = make(map[string]historyPrefix)
	}
	if _, ok := c.history[session.ID]; !ok && len(c.history) >= recentSessionLimit {
		clear(c.history)
	}
	p.updated = session.Updated
	c.history[session.ID] = p
}
