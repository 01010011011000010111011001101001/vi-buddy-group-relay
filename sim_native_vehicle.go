package main

import (
	"math"
	"time"
)

// PublishObservedDrive accepts motion only from the acknowledged exact driver
// of a server-created shared vehicle. The server owns position and lease
// acceptance; the current driver's game simulates physics. This is not an
// engine running on the dedicated relay.
func (w *World) PublishObservedDrive(actor string, id, token, cue uint64, seq uint32, p Vec3, heading float64, now time.Time) error {
	if !actorOK(actor) || token == 0 || cue == 0 || seq == 0 || !p.valid() || !(heading >= 0 && heading < 360) || now.IsZero() {
		return ErrInvalid
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	r := w.entities[id]
	if r == nil {
		return ErrMissing
	}
	s := r.cabin[0]
	if r.owner != "server" || r.entity.SharedSeats == 0 || r.entity.Controller != actor || r.token != token ||
		w.tick >= r.expires || s.Actor != actor || s.Phase != Seated || s.Cue != cue {
		return ErrForbidden
	}
	if r.observedSeq != 0 && (seq-r.observedSeq == 0 || seq-r.observedSeq >= 0x80000000) {
		return ErrSequence
	}
	elapsed := 0.1
	if !r.observedAt.IsZero() {
		if !now.After(r.observedAt) {
			return ErrSequence
		}
		elapsed = math.Min(.35, math.Max(.015, now.Sub(r.observedAt).Seconds()))
	}
	gap := distance(p, r.entity.Position)
	// Bound drive corrections. An initial baseline is much tighter than
	// gaps after regular motion, and handoff never implies teleport consent.
	limit := 2.2
	if !r.observedAt.IsZero() {
		limit = 0.8 + 78*elapsed
	}
	if gap > limit {
		return ErrForbidden
	}
	r.nativeMode = true
	r.observedAt, r.observedSeq = now, seq
	r.entity.Position, r.entity.Heading = p, heading
	r.entity.Speed = math.Min(78, gap/elapsed)
	r.lastInput, r.expires = w.tick, w.tick+leaseTicks
	return nil
}
