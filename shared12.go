package main

import (
	"encoding/binary"
	"math"
	"strconv"
	"time"
)

const sharedPath = "/v8/world"
const drivePath = "/v10/world"
const DriveMotion = 243
const sharedCarID = uint64(5) << 60
const sharedLocal = 244
const sharedRemote = 245
const sharedInput = 246

func NewSharedCabinService() *DedicatedService {
	s := NewWorldPreviewService()
	s.repairMode, s.sharedCabin = true, true
	return s
}

func NewDriveLabService() *DedicatedService {
	s := NewSharedCabinService()
	s.driveLab = true
	return s
}

type cabin12 struct {
	moving    bool
	world     *World
	model, id uint64
	last      time.Time
}

func (c *cabin12) advance(now time.Time) {
	if c.last.IsZero() {
		c.last = now
		return
	}
	for n := min(5, int(now.Sub(c.last)/TickInterval)); n > 0; n-- {
		c.world.Step()
		c.last = c.last.Add(TickInterval)
	}
	if now.Sub(c.last) > 5*TickInterval {
		c.last = now
	}
}
func (c *cabin12) receive(r *worldSession, m *groupMember, b []byte, now time.Time) {
	if m.rev == 0 || now.Sub(m.lastInput) > time.Second ||
		binary.BigEndian.Uint32(b[40:]) != 6 || binary.BigEndian.Uint32(b[52:]) != 0 {
		return
	}
	c.advance(now)
	a := strconv.FormatUint(m.id, 10)
	p := Vec3{X: xyz(m.latest[:], 16), Y: xyz(m.latest[:], 20), Z: xyz(m.latest[:], 24)}
	value, op := binary.BigEndian.Uint64(b[32:]), binary.BigEndian.Uint32(b[44:])
	if binary.BigEndian.Uint32(b[48:]) == DriveMotion {
		if !c.moving || c.id == 0 || distance07(m.latest[:], b) > 8*8 {
			return
		}
		lease, ok := r.sharedLease[m.id]
		if !ok {
			return
		}
		_ = c.world.PublishObservedDrive(a, c.id, lease.Token, value, binary.BigEndian.Uint32(b[12:]),
			Vec3{X: xyz(b, 16), Y: xyz(b, 20), Z: xyz(b, 24)}, xyz(b, 28), now)
		return
	}
	switch op {
	case 1:
		if c.id != 0 || m.id != 1 || value == 0 || distance07(m.latest[:], b) > 12*12 {
			return
		}
		// A deliberately placed, server-owned lab fixture. Do not adopt or
		// alter the exemplar Story Mode car from which the model was sampled.
		e, err := c.world.Spawn("server", SpawnRequest{SimKind: SimVehicle,
			Model: "shared-cabin", SharedSeats: 1, Position: Vec3{X: xyz(b, 16), Y: xyz(b, 20), Z: xyz(b, 24)}, Heading: xyz(b, 28)})
		if err == nil {
			c.model, c.id = value, e.ID
		}
	case 2:
		if value == sharedCarID && c.id != 0 {
			_, _ = c.world.BeginEnter(a, c.id, -1, p)
		}
	case 3:
		if value == sharedCarID && c.id != 0 {
			_, _ = c.world.BeginExit(a, c.id, -1)
		}
	case 4, 5:
		if value != 0 && c.id != 0 {
			lease, err := c.world.FinishSeat(a, c.id, -1, value, op == 4)
			if err == nil && lease != nil {
				// Lease tokens stay server-side. The client presents the current confirmed cue.
				r.sharedLease[m.id] = *lease
			}
		}
	}
}

func (c *cabin12) frames(w *worldSession, out []byte, m *groupMember, now time.Time, pulse uint32) []byte {
	c.advance(now)
	if c.id == 0 || m.rev == 0 || now.Sub(m.lastInput) > time.Second {
		return out
	}
	snap := c.world.Snapshot()
	for _, e := range snap.Entities {
		d := math.Hypot(math.Hypot(e.Position.X-xyz(m.latest[:], 16), e.Position.Y-xyz(m.latest[:], 20)), e.Position.Z-xyz(m.latest[:], 24))
		if e.ID != c.id || d > 60 {
			continue
		}
		car := worldPacket(249, c.model, sharedCarID, pulse)
		if c.moving && math.Abs(e.Speed) > .5 {
			binary.BigEndian.PutUint32(car[44:], 1)
		}
		for i, v := range []float64{e.Position.X, e.Position.Y, e.Position.Z, e.Heading} {
			binary.BigEndian.PutUint32(car[16+i*4:], math.Float32bits(float32(v)))
		}
		out = append(out, car[:]...)
		own := worldPacket(sharedLocal, 0, worldServerID-2, pulse)
		for _, st := range e.Seats {
			id, err := strconv.ParseUint(st.Actor, 10, 32)
			if err != nil || id == 0 {
				continue
			}
			ph := uint32(0)
			switch st.Phase {
			case Entering:
				ph = 1
			case Seated:
				ph = 2
			case Exiting:
				ph = 3
			}
			if id == m.id {
				binary.BigEndian.PutUint64(own[32:], st.Cue)
				binary.BigEndian.PutUint32(own[44:], ph)
			} else {
				x := worldPacket(sharedRemote, st.Cue, id, pulse)
				binary.BigEndian.PutUint32(x[44:], ph)
				out = append(out, x[:]...)
			}
			if !c.moving && (st.Phase == Seated || st.Phase == Exiting) {
				if l, ok := w.sharedLease[id]; ok {
					if id == m.id {
						c.world.HoldParkedCabin(c.id, st.Actor, l.Token)
					}
				}
			}
		}
		out = append(out, own[:]...)
	}
	return out
}
