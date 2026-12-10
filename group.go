package main

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/websocket"
)

const GroupMax = 12
const groupPath = "/v1/group"
const groupProtocol = "vibuddy-group-v1"
const groupOrigin = "https://vi-buddy.invalid"
const groupFrameMax = GroupMax * payloadSize
const groupFlush = 40 * time.Millisecond

type groupPose [payloadSize]byte
type groupMember struct {
	id          uint64
	latest      groupPose
	rev         uint64
	lastInput   time.Time
	mapInterest time.Time
	chatOn      bool
	chatLast    time.Time
	chatPending [][]byte
}
type groupRoom struct {
	members map[uint64]*groupMember
	ends    time.Time
}
type GroupService struct {
	mu          sync.Mutex
	rooms       map[Code]*groupRoom
	connections chan struct{}
}

func NewGroupService() *GroupService {
	return &GroupService{rooms: make(map[Code]*groupRoom), connections: make(chan struct{}, 420)}
}
func (s *GroupService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/healthz" && r.Method == "GET" {
		w.Header().Set("Cache-Control", "no-store")
		fmt.Fprintln(w, "VI Buddy group relay v1")
		return
	}
	if r.URL.Path != groupPath || r.Method != "GET" {
		http.NotFound(w, r)
		return
	}
	if r.Header.Get("Origin") != groupOrigin || r.Header.Get("Sec-WebSocket-Protocol") != groupProtocol {
		http.Error(w, "Expected group launcher", http.StatusForbidden)
		return
	}
	select {
	case s.connections <- struct{}{}:
		defer func() { <-s.connections }()
	default:
		http.Error(w, "Relay is busy", http.StatusServiceUnavailable)
		return
	}
	websocket.Server{Handshake: func(c *websocket.Config, r *http.Request) error { c.Protocol = []string{groupProtocol}; return nil }, Handler: s.handle}.ServeHTTP(w, r)
}
func (s *GroupService) admit(hello string) (Code, *groupRoom, *groupMember, error) {
	var code Code
	var entropy [8]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return code, nil, nil, err
	}
	id := binary.BigEndian.Uint64(entropy[:])
	if id == 0 {
		return code, nil, nil, errors.New("Retry joining this room.")
	}
	host := hello == "host"
	var e error
	if host {
		code, e = NewCode()
	} else if strings.HasPrefix(hello, "join G-") {
		code, e = Parse(strings.TrimPrefix(hello, "join G-"))
	} else {
		e = errors.New("Invalid room request.")
	}
	if e != nil {
		return code, nil, nil, e
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, r := range s.rooms {
		if len(r.members) == 0 || now.After(r.ends) {
			delete(s.rooms, k)
		}
	}
	r := s.rooms[code]
	if host {
		if len(s.rooms) >= 32 || r != nil {
			return code, nil, nil, errors.New("Relay is busy. Please try again shortly.")
		}
		r = &groupRoom{members: make(map[uint64]*groupMember), ends: now.Add(3 * time.Hour)}
		s.rooms[code] = r
	}
	if r == nil {
		return code, nil, nil, errors.New("That room is no longer open. Ask for a new code.")
	}
	if len(r.members) >= GroupMax {
		return code, nil, nil, errors.New("Room is full (12 players).")
	}
	if r.members[id] != nil {
		return code, nil, nil, errors.New("Retry joining this room.")
	}
	m := &groupMember{id: id}
	r.members[id] = m
	return code, r, m, nil
}
func groupValidPose(b []byte) bool {
	if !validPose(b) || binary.BigEndian.Uint64(b[4:12]) == 0 {
		return false
	}
	for _, i := range []int{16, 20, 24, 28} {
		f := float64(math.Float32frombits(binary.BigEndian.Uint32(b[i : i+4])))
		if math.IsNaN(f) || math.IsInf(f, 0) || math.Abs(f) > 100000 || (i == 28 && (f < 0 || f >= 360)) {
			return false
		}
	}
	return true
}
func (s *GroupService) handle(w *websocket.Conn) {
	defer w.Close()
	w.MaxPayloadBytes = 128
	_ = w.SetDeadline(time.Now().Add(8 * time.Second))
	var hello string
	if e := websocket.Message.Receive(w, &hello); e != nil {
		return
	}
	code, r, m, e := s.admit(hello)
	if e != nil {
		_ = websocket.Message.Send(w, "ERR "+e.Error())
		return
	}
	defer func() {
		s.mu.Lock()
		delete(r.members, m.id)
		if len(r.members) == 0 && s.rooms[code] == r {
			delete(s.rooms, code)
		}
		s.mu.Unlock()
	}()
	if websocket.Message.Send(w, "OK G-"+code.String()) != nil {
		return
	}
	done := make(chan struct{})
	defer close(done)
	go s.flush(w, r, m, done)
	for {
		_ = w.SetReadDeadline(time.Now().Add(35 * time.Second))
		var b []byte
		if websocket.Message.Receive(w, &b) != nil {
			return
		}
		if len(b) == 1 && b[0] == 0 {
			continue
		} // connected before the game starts
		if !groupValidPose(b) {
			return
		}
		if binary.BigEndian.Uint32(b[48:]) == EmptyWorldPolicy {
			continue
		}
		now := time.Now()
		if !m.lastInput.IsZero() && now.Sub(m.lastInput) < 12*time.Millisecond {
			continue
		}
		m.lastInput = now
		s.mu.Lock()
		copy(m.latest[:], b)
		m.rev++
		binary.BigEndian.PutUint64(m.latest[4:12], m.id)
		binary.BigEndian.PutUint32(m.latest[12:16], uint32(m.rev))
		s.mu.Unlock()
	}
}
func (s *GroupService) flush(w *websocket.Conn, r *groupRoom, self *groupMember, done <-chan struct{}) {
	defer w.Close()
	tick := time.NewTicker(groupFlush)
	defer tick.Stop()
	seen := make(map[uint64]uint64)
	var frame [groupFrameMax]byte
	for {
		select {
		case <-done:
			return
		case now := <-tick.C:
			if now.After(r.ends) {
				return
			}
		}
		s.mu.Lock()
		k := 0
		for id, m := range r.members {
			if id != self.id && m.rev > seen[id] {
				copy(frame[k:], m.latest[:])
				k += payloadSize
				seen[id] = m.rev
			}
		}
		for id := range seen {
			if r.members[id] == nil {
				delete(seen, id)
			}
		}
		s.mu.Unlock()
		if k > 0 {
			_ = w.SetWriteDeadline(time.Now().Add(3 * time.Second))
			if websocket.Message.Send(w, frame[:k]) != nil {
				return
			}
		}
	}
}

type GroupPeer struct {
	w    *websocket.Conn
	done chan struct{}
	mu   sync.Mutex
	stop sync.Once
}

func (p *GroupPeer) Done() <-chan struct{} { return p.done }
func (p *GroupPeer) Close()                { p.stop.Do(func() { close(p.done); _ = p.w.Close() }) }
func (p *GroupPeer) send(b []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	_ = p.w.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if websocket.Message.Send(p.w, b) != nil {
		p.Close()
	}
}
func (p *GroupPeer) Send(b []byte) {
	if groupValidPose(b) {
		p.send(b)
	}
}

// The only cleartext endpoint allowed is loopback for local integration tests.
func OpenGroup(ctx context.Context, base, code string, host bool, receive func([]byte)) (*GroupPeer, string, error) {
	u, e := url.Parse(base)
	if e != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		(u.Scheme != "wss" && !(u.Scheme == "ws" && u.Hostname() == "127.0.0.1")) {
		return nil, "", errors.New("The group relay has not been set up in this build.")
	}
	u.Path = groupPath
	origin, _ := url.Parse(groupOrigin)
	conf := &websocket.Config{Location: u, Origin: origin, Protocol: []string{groupProtocol}, Version: websocket.ProtocolVersionHybi13}
	dialCtx, stopDial := context.WithTimeout(ctx, 75*time.Second)
	c, e := conf.DialContext(dialCtx)
	stopDial()
	if e != nil {
		return nil, "", e
	}
	c.MaxPayloadBytes = groupFrameMax
	_ = c.SetDeadline(time.Now().Add(8 * time.Second))
	req := "host"
	if !host {
		req = "join " + strings.ToUpper(strings.TrimSpace(code))
	}
	var ack string
	if e = websocket.Message.Send(c, req); e == nil {
		e = websocket.Message.Receive(c, &ack)
	}
	if e != nil {
		_ = c.Close()
		return nil, "", e
	}
	if !strings.HasPrefix(ack, "OK G-") {
		_ = c.Close()
		return nil, "", errors.New(strings.TrimPrefix(ack, "ERR "))
	}
	_ = c.SetDeadline(time.Time{})
	p := &GroupPeer{w: c, done: make(chan struct{})}
	go func() {
		defer p.Close()
		for {
			var b []byte
			if websocket.Message.Receive(c, &b) != nil || len(b) == 0 || len(b)%payloadSize != 0 {
				return
			}
			for i := 0; i < len(b); i += payloadSize {
				if groupValidPose(b[i : i+payloadSize]) {
					receive(b[i : i+payloadSize])
				}
			}
		}
	}()
	go func() {
		tick := time.NewTicker(10 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-p.done:
				return
			case <-ctx.Done():
				p.Close()
				return
			case <-tick.C:
				p.send([]byte{0})
			}
		}
	}()
	return p, strings.TrimPrefix(ack, "OK "), nil
}
