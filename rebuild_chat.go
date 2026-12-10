package main

import (
	"encoding/binary"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const chatMagic = "S6C1"
const chatInterestClip = 237
const chatInterestTag = 0x534d4348
const ChatLimit = 112
const chatQueueCap = 12

type ChatEvent struct {
	Member uint64
	Ready  bool
	Text   string
}

func ChatText(text string) (string, bool) {
	if !utf8.ValidString(text) || len(text) > ChatLimit {
		return "", false
	}
	for _, r := range text {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return "", false
		}
	}
	text = strings.TrimSpace(text)
	return text, text != ""
}
func chatPacket(kind byte, id uint64, text string) []byte {
	b := make([]byte, 13+len(text))
	copy(b, chatMagic)
	b[4] = kind
	binary.BigEndian.PutUint64(b[5:], id)
	copy(b[13:], text)
	return b
}
func ParseChatEvent(b []byte) (ChatEvent, bool) {
	if len(b) < 13 || len(b) > 13+ChatLimit || string(b[:4]) != chatMagic {
		return ChatEvent{}, false
	}
	id := binary.BigEndian.Uint64(b[5:13])
	if id == 0 || id > 0x07ffffff {
		return ChatEvent{}, false
	}
	if b[4] == 2 && len(b) == 13 {
		return ChatEvent{Member: id, Ready: true}, true
	}
	if b[4] != 3 {
		return ChatEvent{}, false
	}
	text, ok := ChatText(string(b[13:]))
	return ChatEvent{Member: id, Text: text}, ok
}
func chatSubscription(b []byte) bool {
	if len(b) != 56 || binary.BigEndian.Uint32(b[48:]) != chatInterestClip ||
		binary.BigEndian.Uint32(b[40:]) != 6 || binary.BigEndian.Uint32(b[44:]) != chatInterestTag ||
		binary.BigEndian.Uint64(b[32:]) != 0 || binary.BigEndian.Uint32(b[52:]) != 0 {
		return false
	}
	for _, v := range b[16:32] {
		if v != 0 {
			return false
		}
	}
	return true
}
func (s *DedicatedService) chatIn(r *groupRoom, m *groupMember, b []byte, now time.Time) {
	s.sessions.mu.Lock()
	defer s.sessions.mu.Unlock()
	if r.members[m.id] != m {
		return
	}
	if chatSubscription(b) {
		if !m.chatOn && m.id <= 0x07ffffff {
			m.chatOn = true
			m.chatPending = append(m.chatPending, chatPacket(2, m.id, ""))
		}
		return
	}
	if !m.chatOn || len(b) < 6 || len(b) > 5+ChatLimit || string(b[:4]) != chatMagic || b[4] != 1 ||
		(!m.chatLast.IsZero() && now.Sub(m.chatLast) < 650*time.Millisecond) {
		return
	}
	text, ok := ChatText(string(b[5:]))
	if !ok {
		return
	}
	m.chatLast = now
	msg := chatPacket(3, m.id, text)
	for _, other := range r.members {
		if other.chatOn && len(other.chatPending) < chatQueueCap {
			other.chatPending = append(other.chatPending, msg)
		}
	}
}
