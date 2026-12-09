package main

import (
	"encoding/binary"
)

const (
	EmptyWorldPolicy  = 239
	emptyWorldPath    = "/v12/world"
	emptyWorldHealth  = "/v12/healthz"
	emptyWorldActorID = worldServerID - 5
	emptyWorldEnabled = 1
)

// NewEmptyWorldService hosts the two-seat car lab without synthetic NPCs or
// ambient population replication. A separate service owns its own room codes.
func NewEmptyWorldService() *DedicatedService {
	s := NewDedicatedService()
	s.sharedCabin, s.driveLab, s.seatDriveLab, s.emptyWorld = true, true, true, true
	return s
}

// IsEmptyWorldPolicyFrame verifies the exact shape of the v12 server-issued
// policy. Authentication depends on the pinned room transport, not these bits.
func IsEmptyWorldPolicyFrame(b []byte) bool {
	return groupValidPose(b) &&
		binary.BigEndian.Uint32(b[48:]) == EmptyWorldPolicy &&
		binary.BigEndian.Uint64(b[4:]) == emptyWorldActorID &&
		binary.BigEndian.Uint32(b[12:]) != 0 &&
		binary.BigEndian.Uint64(b[16:]) == 0 &&
		binary.BigEndian.Uint64(b[24:]) == 0 &&
		binary.BigEndian.Uint64(b[32:]) == emptyWorldEnabled &&
		binary.BigEndian.Uint64(b[40:]) == uint64(6)<<32 &&
		binary.BigEndian.Uint32(b[52:]) == 0
}
