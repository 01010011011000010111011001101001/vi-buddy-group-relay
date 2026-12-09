package main

import (
	"context"
	"encoding/binary"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestGroupRoomTwelvePlayers(t *testing.T) {
	srv := httptest.NewServer(NewGroupService())
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	endpoint := "ws" + strings.TrimPrefix(srv.URL, "http")
	p := make([]*GroupPeer, GroupMax)
	inbox := make([]chan []byte, GroupMax)
	code := ""
	for i := range p {
		inbox[i] = make(chan []byte, 128)
		peer, c, e := OpenGroup(ctx, endpoint, code, i == 0, func(b []byte) { inbox[i] <- append([]byte(nil), b...) })
		if e != nil {
			t.Fatal(e)
		}
		code = c
		p[i] = peer
		defer peer.Close()
	}
	if _, _, e := OpenGroup(ctx, endpoint, code, false, func([]byte) {}); e == nil || !strings.Contains(e.Error(), "full") {
		t.Fatalf("13th player should be rejected: %v", e)
	}
	for i, peer := range p {
		var b [payloadSize]byte
		copy(b[:4], "VIB6")
		binary.BigEndian.PutUint64(b[4:12], 1)
		binary.BigEndian.PutUint32(b[12:16], 1)
		binary.BigEndian.PutUint64(b[32:40], uint64(i+1))
		peer.Send(b[:])
	}
	for i, ch := range inbox {
		seen := map[uint64]bool{}
		for len(seen) < GroupMax-1 {
			select {
			case b := <-ch:
				m := binary.BigEndian.Uint64(b[32:40])
				if m == uint64(i+1) {
					t.Fatal("self echo")
				}
				seen[binary.BigEndian.Uint64(b[4:12])] = true
			case <-ctx.Done():
				t.Fatalf("player %d received %d of %d unique peers", i, len(seen), GroupMax-1)
			}
		}
	}
	p[11].Close()
	until := time.Now().Add(2 * time.Second)
	for {
		other, _, e := OpenGroup(ctx, endpoint, code, false, func([]byte) {})
		if e == nil {
			other.Close()
			break
		}
		if time.Now().After(until) {
			t.Fatal("slot didn't reopen:", e)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestGroupRoomsIsolated(t *testing.T) {
	srv := httptest.NewServer(NewGroupService())
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	endpoint := "ws" + strings.TrimPrefix(srv.URL, "http")
	host, code, e := OpenGroup(ctx, endpoint, "", true, func([]byte) {})
	if e != nil {
		t.Fatal(e)
	}
	defer host.Close()
	good := make(chan bool, 1)
	wrong := make(chan bool, 1)
	other, _, e := OpenGroup(ctx, endpoint, "", true, func([]byte) { wrong <- true })
	if e != nil {
		t.Fatal(e)
	}
	defer other.Close()
	guest, _, e := OpenGroup(ctx, endpoint, code, false, func([]byte) { good <- true })
	if e != nil {
		t.Fatal(e)
	}
	defer guest.Close()
	var b [payloadSize]byte
	copy(b[:4], "VIB6")
	binary.BigEndian.PutUint64(b[4:12], 1)
	host.Send(b[:])
	select {
	case <-good:
	case <-ctx.Done():
		t.Fatal("member did not receive pose")
	}
	select {
	case <-wrong:
		t.Fatal("pose crossed rooms")
	case <-time.After(120 * time.Millisecond):
	}
}
