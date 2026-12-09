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

	holdExitLease bool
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

// BeginEnterAvailable atomically reserves the driver seat, or the front
// passenger seat if the driver already has a reservation or occupancy.
// An existing occupant must exit and explicitly request entry again.
func (w *World) BeginEnterAvailable(actor string, id uint64, p Vec3) (SeatState, error) {
	if !actorOK(actor) || !p.valid() {
		return SeatState{}, ErrInvalid
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	r := w.entities[id]
	if r == nil {
		return SeatState{}, ErrMissing
	}
	if r.entity.SharedSeats != 2 {
		return SeatState{}, ErrInvalid
	}
	if distance(p, r.entity.Position) > enterRadius {
		return SeatState{}, ErrForbidden
	}
	if w.busyInCar(actor) || math.Abs(r.entity.Speed) > stoppedSpeed {
		return SeatState{}, ErrBusy
	}
	for i := 0; i < 2; i++ {
		s := &r.cabin[i]
		if s.Actor == "" {
			return w.begin(s, i-1, actor, Entering)
		}
	}
	return SeatState{}, ErrBusy
}

func (w *World) BeginExit(actor string, id uint64, seat int) (SeatState, error) {
	return w.beginExit(actor, id, seat, false)
}

// BeginObservedExit retains a confirmed driver's parked reservation through
// the native exit animation, which may outlast the motion lease. Exiting
// never confers permission to publish observed driving motion.
func (w *World) BeginObservedExit(actor string, id uint64, seat int) (SeatState, error) {
	return w.beginExit(actor, id, seat, true)
}

func (w *World) beginExit(actor string, id uint64, seat int, retainDriver bool) (SeatState, error) {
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
	hold := retainDriver && seat == -1
	if hold && (r.entity.Controller != actor || r.token == 0 || w.tick >= r.expires) {
		return SeatState{}, ErrForbidden
	}
	if _, err := w.begin(s, seat, actor, Exiting); err != nil {
		return SeatState{}, err
	}
	if hold {
		s.holdExitLease = true
		r.expires = max(r.expires, s.Deadline)
	}
	return *s, nil
}

// FinishSeat applies an acknowledgement of the local GTA transition. The
// driver receives a private input lease only after confirming entry. Stale,
// replayed and wrong-actor acknowledgements never affect a seat.
func (w *World) FinishSeat(actor string, id uint64, seat int, cue uint64, success bool) (*SimLease, error) {
	return w.finishSeat(actor, id, seat, cue, success, false)
}

// FinishObservedSeat accepts the result of already-reserved passenger entry
// even if the driver started moving since the original stopped-car check.
func (w *World) FinishObservedSeat(actor string, id uint64, seat int, cue uint64, success bool) (*SimLease, error) {
	return w.finishSeat(actor, id, seat, cue, success, true)
}

func (w *World) finishSeat(actor string, id uint64, seat int, cue uint64, success, movingPassengerOK bool) (*SimLease, error) {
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
			r.restoreExit(s, w.tick)
			return nil, nil
		}
		if seat == -1 {
			release(r)
		}
		*s = SeatState{}
		return nil, nil
	}
	if !success || ((!movingPassengerOK || seat == -1) && math.Abs(r.entity.Speed) > stoppedSpeed) {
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

func (r *record) restoreExit(s *SeatState, now uint64) {
	if s.holdExitLease && r.entity.Controller == s.Actor && r.token != 0 {
		r.expires = now + leaseTicks
	}
	s.Phase, s.Deadline, s.holdExitLease = Seated, 0, false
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
			r.restoreExit(s, now)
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
