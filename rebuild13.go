package main

import (
	"encoding/binary"
	"time"
)

const rebuildPath = "/v13/world"
const rebuildHealth = "/v13/healthz"
const rebuildVersion = "v13-rebuild-private"
const rebuildPeerTag = 0x534d3700

func NewRebuildService() *DedicatedService {
	s := NewEmptyWorldService()
	s.rebuild = true
	return s
}
func rebuildInput(member uint64, b []byte) bool {
	clip := binary.BigEndian.Uint32(b[48:])
	switch clip {
	case 0:
		return binary.BigEndian.Uint32(b[40:]) == 0 && binary.BigEndian.Uint32(b[44:])&^7 == rebuildPeerTag &&
			(xyz(b, 16) != 0 || xyz(b, 20) != 0 || xyz(b, 24) != 0)
	case DriveMotion, sharedInput:
		// The observer build never owns a car. This is enforced by membership,
		// not a client-supplied "host" flag.
		return member == 1
	default:
		return false
	}
}

// New frames are opt-in in both directions: a v0.7 peer does not expose
// world-wide position to v0.8, and never receives this frame itself.
const RebuildMarker uint32 = 238
const RebuildMapSubscribe uint32 = 0x534d3801
const RebuildMapPosition uint32 = 0x534d3802

func rebuildMapFrames(out []byte, r *groupRoom, self *groupMember, now time.Time, seq uint32) []byte {
	subscribed := func(m *groupMember) bool {
		return !m.mapInterest.IsZero() && now.Sub(m.mapInterest) < 5*time.Second
	}
	if !subscribed(self) {
		return out
	}
	for id, m := range r.members {
		if id == self.id || !subscribed(m) || m.rev == 0 || now.Sub(m.lastInput) > time.Second {
			continue
		}
		f := worldPacket(RebuildMarker, 0, id, seq)
		copy(f[16:28], m.latest[16:28])
		binary.BigEndian.PutUint32(f[44:], RebuildMapPosition)
		out = append(out, f[:]...)
	}
	return out
}
