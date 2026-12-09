package main

import "math"

// SharedSeats opts a spawned lab car into this protocol. The driver is -1,
// passengers 0..2. Every client's representation uses the same entity ID.
const MaxSharedSeats = 4
const transitionTicks = 180
const enterRadius = 5.0
const stoppedSpeed = 1.5

type SeatPhase string

const (
	Entering SeatPhase = "entering"
	Seated   SeatPhase = "seated"
	Exiting  SeatPhase = "exiting"
)

// SeatState contains authoritative occupancy and a visual transition cue.
// Cue identifies one transition, not a driving credential.
type SeatState struct {
	Seat     int       `json:"seat"`
	Actor    string    `json:"actor"`
	Phase    SeatPhase `json:"phase"`
	Cue      uint64    `json:"cue"`
	Started  uint64    `json:"started"`
	Deadline uint64    `json:"deadline,omitempty"`
}

func (w *World) seatRecord(id uint64, seat int) (*record, *SeatState, error) {
	r := w.entities[id]
	if r == nil {
		return nil, nil, ErrMissing
	}
	if seat < -1 || seat >= r.entity.SharedSeats-1 {
		return nil, nil, ErrInvalid
	}
	return r, &r.cabin[seat+1], nil
}

func (w *World) busyInCar(actor string) bool {
	for _, r := range w.entities {
		if r.entity.Controller == actor {
			return true
		}
		for _, s := range r.cabin {
			if s.Actor == actor {
				return true
			}
		}
	}
	return false
}

func (w *World) begin(s *SeatState, seat int, actor string, phase SeatPhase) (SeatState, error) {
	if w.cueID >= maxWireInteger {
		return SeatState{}, ErrCapacity
	}
	w.cueID++
	*s = SeatState{Seat: seat, Actor: actor, Phase: phase, Cue: w.cueID,
		Started: w.tick, Deadline: w.tick + transitionTicks}
	return *s, nil
}

// BeginEnter reserves one exact seat. Position is the client's reported
// Story Mode position, not server evidence of GTA collision or proximity.
func (w *World) BeginEnter(actor string, id uint64, seat int, p Vec3) (SeatState, error) {
	if !actorOK(actor) || !p.valid() {
		return SeatState{}, ErrInvalid
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	r, s, err := w.seatRecord(id, seat)
	if err != nil {
		return SeatState{}, err
	}
	if distance(p, r.entity.Position) > enterRadius {
		return SeatState{}, ErrForbidden
	}
	if s.Actor != "" || w.busyInCar(actor) || math.Abs(r.entity.Speed) > stoppedSpeed {
		return SeatState{}, ErrBusy
	}
	return w.begin(s, seat, actor, Entering)
}

func (w *World) BeginExit(actor string, id uint64, seat int) (SeatState, error) {
	if !actorOK(actor) {
		return SeatState{}, ErrInvalid
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	r, s, err := w.seatRecord(id, seat)
	if err != nil {
		return SeatState{}, err
	}
	if s.Actor != actor || s.Phase != Seated {
		return SeatState{}, ErrForbidden
	}
	if math.Abs(r.entity.Speed) > stoppedSpeed {
		return SeatState{}, ErrBusy
	}
	return w.begin(s, seat, actor, Exiting)
}

// FinishSeat applies an acknowledgement of the local GTA transition. The
// driver receives a private input lease only after confirming entry. Stale,
// replayed and wrong-actor acknowledgements never affect a seat.
func (w *World) FinishSeat(actor string, id uint64, seat int, cue uint64, success bool) (*SimLease, error) {
	if !actorOK(actor) || cue == 0 {
		return nil, ErrInvalid
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	r, s, err := w.seatRecord(id, seat)
	if err != nil {
		return nil, err
	}
	if s.Actor != actor || s.Cue != cue || s.Deadline <= w.tick || (s.Phase != Entering && s.Phase != Exiting) {
		return nil, ErrForbidden
	}
	if s.Phase == Exiting {
		if !success {
			s.Phase, s.Deadline = Seated, 0
			return nil, nil
		}
		if seat == -1 {
			release(r)
		}
		*s = SeatState{}
		return nil, nil
	}
	if !success || math.Abs(r.entity.Speed) > stoppedSpeed {
		*s = SeatState{}
		if success {
			return nil, ErrBusy
		}
		return nil, nil
	}
	var lease *SimLease
	if seat == -1 {
		l, err := w.grant(r, actor)
		if err != nil {
			return nil, err
		}
		lease = &l
	}
	s.Phase, s.Deadline = Seated, 0
	return lease, nil
}

func (r *record) expireCabin(now uint64) {
	for i := range r.cabin {
		s := &r.cabin[i]
		if s.Deadline == 0 || now < s.Deadline {
			continue
		}
		if s.Phase == Entering {
			*s = SeatState{}
		} else if s.Phase == Exiting {
			s.Phase, s.Deadline = Seated, 0
		}
	}
}

// HoldParkedCabin is for a server-owned stationary fixture only. It keeps
// a committed driver seat reserved while native entry/exit is being tested.
// It grants no input rights and must only be called for a fresh room member.
func (w *World) HoldParkedCabin(id uint64, actor string, token uint64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	r := w.entities[id]
	if r == nil || r.owner != "server" || r.entity.SharedSeats == 0 ||
		r.token == 0 || r.token != token || r.entity.Controller != actor ||
		r.input.Sequence != 0 || r.cabin[0].Actor != actor {
		return
	}
	r.expires = w.tick + leaseTicks
}
