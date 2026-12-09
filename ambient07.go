package main

import (
	"encoding/binary"
	"math"
	"time"
)

const ambientCar07 = 251
const ambientDriver07 = 252
const ambientMax07 = 12
const ambientTTL07 = 1700 * time.Millisecond
const ambientIDBase07 = uint64(1) << 60
const driverIDFlag07 = uint64(1) << 61

type ambientTrack07 struct {
	frame       groupPose
	owner       uint64
	source      uint32
	expires     time.Time
	driverModel uint64
	driverUntil time.Time
}

func distance07(a, b []byte) float64 {
	dx, dy, dz := xyz(a, 16)-xyz(b, 16), xyz(a, 20)-xyz(b, 20), xyz(a, 24)-xyz(b, 24)
	return dx*dx + dy*dy + dz*dz
}
func (w *worldSession) expireAmbient(now time.Time) {
	for id, e := range w.ambient {
		if !now.Before(e.expires) {
			delete(w.ambient, id)
		}
	}
}
func (w *worldSession) observeAmbient(m *groupMember, b []byte, now time.Time) {
	// An observation only describes a nearby actual vehicle. It cannot set
	// simulated physics, overwrite another player's vehicle, or create an NPC.
	if binary.BigEndian.Uint32(b[40:]) != 6 || binary.BigEndian.Uint32(b[52:]) != 0 ||
		binary.BigEndian.Uint64(b[32:]) == 0 || m.rev == 0 ||
		now.Sub(m.lastInput) > time.Second || distance07(b, m.latest[:]) > 80*80 {
		return
	}
	// Keep the server's own bounded entity IDs separate from ephemeral local handles.
	source := binary.BigEndian.Uint32(b[44:])
	if source == 0 {
		return
	}
	model := binary.BigEndian.Uint64(b[32:])
	w.expireAmbient(now)
	var found uint64
	owned := 0
	for id, e := range w.ambient {
		if e.owner == m.id {
			owned++
			if e.source == source {
				found = id
			}
			continue
		}
		// Suppress a second report of an already-tracked nearby identical vehicle.
		// This is a conservative visual deduplication heuristic, not proof of identity.
		if binary.BigEndian.Uint64(e.frame[32:]) == model && distance07(e.frame[:], b) < 9 &&
			math.Abs(xyz(e.frame[:], 24)-xyz(b, 24)) < 1.8 {
			return
		}
	}
	if found == 0 {
		if owned >= 3 || len(w.ambient) >= ambientMax07 {
			return
		}
		w.nextAmbient++
		found = ambientIDBase07 | uint64(w.nextAmbient)
	}
	var pose groupPose
	copy(pose[:], b)
	binary.BigEndian.PutUint64(pose[4:], found)
	binary.BigEndian.PutUint32(pose[44:], 0)
	e := w.ambient[found]
	if binary.BigEndian.Uint64(e.frame[32:]) != model {
		e.driverModel = 0
		e.driverUntil = time.Time{}
	}
	e.frame, e.owner, e.source, e.expires = pose, m.id, source, now.Add(ambientTTL07)
	w.ambient[found] = e
}
func (w *worldSession) observeDriver(m *groupMember, b []byte, now time.Time) {
	if binary.BigEndian.Uint32(b[40:]) != 6 || binary.BigEndian.Uint32(b[52:]) != 0 ||
		m.rev == 0 || now.Sub(m.lastInput) > time.Second || distance07(b, m.latest[:]) > 80*80 {
		return
	}
	localCar := binary.BigEndian.Uint32(b[44:])
	model := binary.BigEndian.Uint64(b[32:])
	if localCar == 0 || model == 0 {
		return
	}
	for id, e := range w.ambient {
		if e.owner != m.id || e.source != localCar || !now.Before(e.expires) || distance07(e.frame[:], b) > 36 {
			continue
		}
		e.driverModel = model
		e.driverUntil = now.Add(ambientTTL07)
		w.ambient[id] = e
		return
	}
}
func (w *worldSession) appendAmbient(frame []byte, self *groupMember, now time.Time, pulse uint32) []byte {
	w.expireAmbient(now)
	if self.rev == 0 || now.Sub(self.lastInput) > time.Second {
		return frame
	}
	for id, e := range w.ambient {
		if e.owner == self.id || distance07(e.frame[:], self.latest[:]) > 125*125 {
			continue
		}
		p := e.frame
		binary.BigEndian.PutUint32(p[12:], pulse)
		frame = append(frame, p[:]...)
		if e.driverModel != 0 && now.Before(e.driverUntil) {
			d := worldPacket(ambientDriver07, e.driverModel, id|driverIDFlag07, pulse)
			copy(d[16:32], p[16:32])
			frame = append(frame, d[:]...)
		}
	}
	return frame
}
