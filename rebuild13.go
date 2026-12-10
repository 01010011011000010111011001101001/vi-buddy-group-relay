package main

import (
	"encoding/binary"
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
		return binary.BigEndian.Uint32(b[40:]) == 0 && binary.BigEndian.Uint32(b[44:])&^1 == rebuildPeerTag &&
			(xyz(b, 16) != 0 || xyz(b, 20) != 0 || xyz(b, 24) != 0)
	case DriveMotion, sharedInput:
		// The observer build never owns a car. This is enforced by membership,
		// not a client-supplied "host" flag.
		return member == 1
	default:
		return false
	}
}
