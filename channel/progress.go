package channel

import (
	"crypto/rand"
	"fmt"
	"strings"
	"time"

	"github.com/cristiangirlea/adanext-ada/tool"
	p "github.com/cristiangirlea/harness/contracts/pluginproto"
)

// A run sends its start, at most progressUpdates updates and its end: chats have no message edit.
const (
	progressUpdates = 2
	progressEvery   = time.Minute
	progressShown   = 5
)

type progressMessages struct {
	send    func(text string)
	now     func() time.Time
	updates int
	last    time.Time
	pending []string
	hidden  int
}

func (h *Host) progress(in *p.Inbound) *progressMessages {
	return &progressMessages{now: time.Now, send: func(text string) {
		delivery := p.Deliver{Type: p.TypeDeliver, ID: rand.Text()[:12], ChatID: in.Chat.ID, ReplyTo: &in.ID, Text: promptText(text)}
		if err := h.ledger.record(outRecord{Deliver: &delivery}); err != nil {
			h.service.status(h.Name, fmt.Sprintf("progress message: %v", err))
		}
	}}
}

func (m *progressMessages) report(line tool.Progress) {
	switch {
	case line.Start:
		m.updates, m.pending, m.hidden = 0, nil, 0
		m.flush(line.Text)
	case line.End:
		m.flush(line.Text)
	default:
		m.pending = append(m.pending, line.Text)
		if m.updates < progressUpdates && m.now().Sub(m.last) >= progressEvery {
			m.updates++
			m.flush("")
		}
	}
}

func (m *progressMessages) flush(line string) {
	if line != "" {
		m.pending = append(m.pending, line)
	}
	if over := len(m.pending) - progressShown; over > 0 {
		m.hidden += over
		m.pending = m.pending[over:]
	}
	if len(m.pending) == 0 {
		return
	}
	text := strings.Join(m.pending, "\n")
	if m.hidden == 1 {
		text = "(1 earlier step not shown)\n" + text
	} else if m.hidden > 1 {
		text = fmt.Sprintf("(%d earlier steps not shown)\n%s", m.hidden, text)
	}
	m.send(text)
	m.last, m.pending, m.hidden = m.now(), nil, 0
}
