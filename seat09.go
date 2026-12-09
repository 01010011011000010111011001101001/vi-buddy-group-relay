package main

import (
	"encoding/binary"
	"time"
)

const seatPath09 = "/v5/world"
const seatHealth09 = "/v5/healthz"
const SeatMarker09 = 253
const seatFresh09 = 1300 * time.Millisecond
const maxSeatFrame09 = maxWorldFrame + GroupMax*payloadSize

type seatObservation09 struct {
	car uint64
	at  time.Time
}

func IsSeatFrame09(b []byte) bool {
	return groupValidPose(b) && binary.BigEndian.Uint32(b[48:]) == SeatMarker09
}
func (w *worldSession) receiveSeat09(m *groupMember, b []byte, now time.Time) {
	if w.registry == nil || !IsSeatFrame09(b) || m.rev == 0 ||
		now.Sub(m.lastInput) > time.Second || distance07(b, m.latest[:]) > 16*16 ||
		binary.BigEndian.Uint32(b[40:]) != 6 || binary.BigEndian.Uint32(b[52:]) != 0 {
		return
	}
	mode, token := binary.BigEndian.Uint64(b[32:]), binary.BigEndian.Uint32(b[44:])
	if mode == 0 && token == 0 {
		w.seats09[m.id] = seatObservation09{at: now}
		return
	}
	if mode != 1 || token == 0 {
		return
	}
	src, exists := w.registry.latest[m.id]
	if !exists || src.token != token || now.Sub(src.last) > seatFresh09 {
		return
	}
	// Only a validated observation of the reporter's own occupied car can
	// attach their visual avatar. Never deduce a shared passenger car by proximity.
	w.seats09[m.id] = seatObservation09{registryID | uint64(src.id), now}
}
func (w *worldSession) sendSeats09(out []byte, carFrom int, viewer *groupMember, now time.Time, pulse uint32) []byte {
	if len(w.seats09) == 0 {
		return out
	}
	nearby := map[uint64]bool{}
	for b := out[carFrom:]; len(b) >= payloadSize; b = b[payloadSize:] {
		if d := binary.BigEndian.Uint32(b[48:]); d == 249 {
			nearby[binary.BigEndian.Uint64(b[4:])] = true
		}
	}
	for actor, obs := range w.seats09 {
		if now.Sub(obs.at) >= seatFresh09 {
			delete(w.seats09, actor)
			continue
		}
		if actor == viewer.id || (obs.car != 0 && !nearby[obs.car]) {
			continue
		}
		p := worldPacket(SeatMarker09, obs.car, actor, pulse)
		binary.BigEndian.PutUint32(p[44:], 1)
		out = append(out, p[:]...)
	}
	return out
}
