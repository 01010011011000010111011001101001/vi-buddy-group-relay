// Package platformworld implements a room-local, fixed-step simulation of
// mod-defined entities. It does not simulate or mutate a GTA game process.
package main

import (
	"errors"
	"math"
	"sort"
	"sync"
	"time"
)

const (
	TickInterval        = 50 * time.Millisecond
	TickSeconds         = 0.05
	leaseTicks          = 40
	inputTicks          = 10
	MaxEntities         = 128
	MaxEntitiesPerOwner = 32
	MaxNameBytes        = 64
	MaxPathPoints       = 24
	WorldBound          = 100000.0
	MaxSpeed            = 45.0
	// Keep allocated identifiers inside the exactly representable JSON integer range.
	maxWireInteger = (1 << 53) - 1
)

var (
	ErrInvalid   = errors.New("invalid world request")
	ErrCapacity  = errors.New("world capacity reached")
	ErrMissing   = errors.New("entity not found")
	ErrForbidden = errors.New("world action not authorized")
	ErrBusy      = errors.New("vehicle already controlled")
	ErrSequence  = errors.New("input not newer")
)

type SimKind string

const (
	SimVehicle SimKind = "vehicle"
	NPC        SimKind = "npc"
	Prop       SimKind = "prop"
)

type Vec3 struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	Z float64 `json:"z"`
}

type SpawnRequest struct {
	SharedSeats int     `json:"shared_seats,omitempty"`
	SimKind     SimKind `json:"kind"`
	Model       string  `json:"model"`
	Position    Vec3    `json:"position"`
	Heading     float64 `json:"heading"`
	Path        []Vec3  `json:"path,omitempty"`
	Speed       float64 `json:"speed,omitempty"`
}

type ControlInput struct {
	Token    uint64  `json:"token"`
	Sequence uint64  `json:"sequence"`
	Throttle float64 `json:"throttle"`
	Steering float64 `json:"steering"`
	Brake    bool    `json:"brake"`
	Doors    uint8   `json:"doors"`
	Engine   bool    `json:"engine"`
	Lights   bool    `json:"lights"`
}

type SimLease struct {
	EntityID  uint64 `json:"entity_id"`
	Token     uint64 `json:"token"`
	ExpiresAt uint64 `json:"expires_at"`
}

type SimEntity struct {
	SharedSeats int         `json:"shared_seats,omitempty"`
	Seats       []SeatState `json:"seats,omitempty"`
	ID          uint64      `json:"id"`
	SimKind     SimKind     `json:"kind"`
	Model       string      `json:"model"`
	Position    Vec3        `json:"position"`
	Heading     float64     `json:"heading"`
	Speed       float64     `json:"speed"`
	Controller  string      `json:"controller,omitempty"`
	Doors       uint8       `json:"doors"`
	Engine      bool        `json:"engine"`
	Lights      bool        `json:"lights"`
}

type Snapshot struct {
	Tick     uint64      `json:"tick"`
	Entities []SimEntity `json:"entities"`
}

type record struct {
	nativeMode                bool
	observedAt                time.Time
	observedSeq               uint32
	observedCredit            float64
	cabin                     [MaxSharedSeats]SeatState
	entity                    SimEntity
	owner                     string
	path                      []Vec3 // owned immutable copy, includes the spawn point
	pathTo                    int
	pathSpeed                 float64
	token, expires, lastInput uint64
	input                     ControlInput
}

type World struct {
	mu                             sync.Mutex
	tick, entityID, leaseID, cueID uint64
	entities                       map[uint64]*record
}

// NewSim creates an isolated, in-memory room world. Call Step once per tick from
// the server's clock, and pass authenticated room-local member IDs as actors.
func NewSim() *World { return &World{entities: make(map[uint64]*record)} }

func within(x, limit float64) bool { return x >= -limit && x <= limit }
func (p Vec3) valid() bool {
	return within(p.X, WorldBound) && within(p.Y, WorldBound) && within(p.Z, WorldBound)
}
func distance(a, b Vec3) float64 { return math.Hypot(math.Hypot(b.X-a.X, b.Y-a.Y), b.Z-a.Z) }
func actorOK(s string) bool      { return len(s) > 0 && len(s) <= 128 }
func modelOK(s string) bool {
	if len(s) == 0 || len(s) > MaxNameBytes {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}
func spawnOK(req SpawnRequest) bool {
	if req.SharedSeats < 0 || req.SharedSeats > MaxSharedSeats || (req.SharedSeats != 0 && req.SimKind != SimVehicle) || !modelOK(req.Model) || !req.Position.valid() ||
		!(req.Heading >= 0 && req.Heading < 360) || len(req.Path) > MaxPathPoints {
		return false
	}
	switch req.SimKind {
	case Prop, SimVehicle:
		return len(req.Path) == 0 && req.Speed == 0
	case NPC:
		if len(req.Path) == 0 {
			return req.Speed == 0
		}
		if !(req.Speed > 0 && req.Speed <= 12) {
			return false
		}
		previous := req.Position
		for _, p := range req.Path {
			if !p.valid() || distance(previous, p) < 0.05 {
				return false
			}
			previous = p
		}
		return distance(previous, req.Position) >= 0.05
	default:
		return false
	}
}

func (w *World) Spawn(owner string, req SpawnRequest) (SimEntity, error) {
	if !actorOK(owner) || !spawnOK(req) {
		return SimEntity{}, ErrInvalid
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.entities) >= MaxEntities || w.entityID >= maxWireInteger {
		return SimEntity{}, ErrCapacity
	}
	owned := 0
	for _, r := range w.entities {
		if r.owner == owner {
			owned++
		}
	}
	if owned >= MaxEntitiesPerOwner {
		return SimEntity{}, ErrCapacity
	}
	w.entityID++
	e := SimEntity{ID: w.entityID, SimKind: req.SimKind, Model: req.Model, Position: req.Position, Heading: req.Heading, SharedSeats: req.SharedSeats}
	r := &record{entity: e, owner: owner, pathSpeed: req.Speed, pathTo: 1}
	if len(req.Path) > 0 {
		r.path = make([]Vec3, len(req.Path)+1)
		r.path[0] = req.Position
		copy(r.path[1:], req.Path)
	}
	if w.entities == nil {
		w.entities = make(map[uint64]*record)
	}
	w.entities[e.ID] = r
	return e, nil
}

// Acquire gives a room member an exclusive, short vehicle lease. Room
// policy (membership, proximity, capacity) belongs to the server above this
// package. Calling again with the same actor returns the same active lease.
func (w *World) Acquire(actor string, id uint64) (SimLease, error) {
	if !actorOK(actor) {
		return SimLease{}, ErrInvalid
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	r := w.entities[id]
	if r == nil {
		return SimLease{}, ErrMissing
	}
	if r.entity.SimKind != SimVehicle || r.entity.SharedSeats != 0 {
		return SimLease{}, ErrInvalid
	}
	if r.token != 0 {
		if r.entity.Controller != actor {
			return SimLease{}, ErrBusy
		}
		return SimLease{id, r.token, r.expires}, nil
	}
	for _, other := range w.entities {
		for _, s := range other.cabin {
			if s.Actor == actor {
				return SimLease{}, ErrBusy
			}
		}
	}
	return w.grant(r, actor)
}

// Caller holds the world lock.
func (w *World) grant(r *record, actor string) (SimLease, error) {
	if w.leaseID >= maxWireInteger {
		return SimLease{}, ErrCapacity
	}
	w.leaseID++
	r.entity.Controller = actor
	r.token, r.expires = w.leaseID, w.tick+leaseTicks
	return SimLease{r.entity.ID, r.token, r.expires}, nil
}

func (w *World) Input(actor string, id uint64, in ControlInput) error {
	if !actorOK(actor) || in.Token == 0 || in.Sequence == 0 || in.Sequence > maxWireInteger ||
		!within(in.Throttle, 1) || !within(in.Steering, 1) || in.Doors&^0x0f != 0 {
		return ErrInvalid
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	r := w.entities[id]
	if r == nil {
		return ErrMissing
	}
	if r.entity.Controller != actor || r.token != in.Token || w.tick >= r.expires ||
		(r.entity.SharedSeats != 0 && r.cabin[0].Phase != Seated) || r.nativeMode {
		return ErrForbidden
	}
	if in.Sequence <= r.input.Sequence {
		return ErrSequence
	}
	r.input, r.lastInput, r.expires = in, w.tick, w.tick+leaseTicks
	return nil
}

func release(r *record) {
	r.entity.Controller = ""
	r.token, r.expires, r.lastInput = 0, 0, 0
	r.input = ControlInput{}
	r.observedAt = time.Time{}
	r.observedSeq = 0
	r.observedCredit = 0
	if r.nativeMode {
		r.entity.Speed = 0
	}
}

// Release is idempotent after the lease or target is gone. A stale lease
// cannot clear a different member's newer lease.
func (w *World) Release(actor string, id, token uint64) error {
	if !actorOK(actor) || token == 0 {
		return ErrInvalid
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	r := w.entities[id]
	if r == nil || r.token == 0 {
		return nil
	}
	if r.entity.Controller != actor || r.token != token || r.entity.SharedSeats != 0 {
		return ErrForbidden
	}
	release(r)
	return nil
}

func (w *World) Disconnect(actor string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, r := range w.entities {
		if r.entity.Controller == actor && r.token != 0 {
			release(r)
		}
		for i := range r.cabin {
			if r.cabin[i].Actor == actor {
				r.cabin[i] = SeatState{}
			}
		}
	}
}

// Remove deletes an owned spawn (including its active lease). Repeating it
// after deletion is harmless, and IDs are never reused in this room world.
func (w *World) Remove(actor string, id uint64) error {
	if !actorOK(actor) {
		return ErrInvalid
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if r := w.entities[id]; r != nil {
		if r.owner != actor {
			return ErrForbidden
		}
		for _, s := range r.cabin {
			if s.Actor != "" {
				return ErrBusy
			}
		}
		delete(w.entities, id)
	}
	return nil
}

func normalized(h float64) float64 {
	h = math.Mod(h, 360)
	if h < 0 {
		h += 360
	}
	return h
}
func approach(x, target, amount float64) float64 {
	if x < target {
		return math.Min(x+amount, target)
	}
	return math.Max(x-amount, target)
}
func (r *record) drive(now uint64) {
	e := &r.entity
	r.expireCabin(now)
	if r.token != 0 && now >= r.expires {
		release(r)
		r.cabin[0] = SeatState{}
	}
	if r.nativeMode {
		if r.token == 0 || now-r.lastInput > inputTicks {
			e.Speed = 0
		}
		return
	}
	if r.token == 0 || r.input.Sequence == 0 || now-r.lastInput > inputTicks ||
		(e.SharedSeats != 0 && r.cabin[0].Phase != Seated) {
		e.Speed = approach(e.Speed, 0, 20*TickSeconds)
	} else {
		in := r.input
		e.Doors, e.Engine, e.Lights = in.Doors, in.Engine, in.Lights
		target := in.Throttle * MaxSpeed
		rate := 9.0
		if in.Brake || !in.Engine {
			target, rate = 0, 25
		}
		if target < 0 {
			target *= 0.3
		}
		e.Speed = approach(e.Speed, target, rate*TickSeconds)
		// Do not turn in place; reversing reverses steering direction.
		e.Heading = normalized(e.Heading + in.Steering*math.Copysign(math.Min(math.Abs(e.Speed)/4, 1), e.Speed)*80*TickSeconds)
	}
	rad := e.Heading * math.Pi / 180
	next := Vec3{e.Position.X + math.Sin(rad)*e.Speed*TickSeconds,
		e.Position.Y + math.Cos(rad)*e.Speed*TickSeconds, e.Position.Z}
	if next.valid() {
		e.Position = next
	} else {
		e.Speed = 0
	}
}
func (r *record) walk() {
	if len(r.path) == 0 {
		return
	}
	e := &r.entity
	e.Speed = r.pathSpeed
	remaining := r.pathSpeed * TickSeconds
	// Adjacent points are at least 5 cm apart, which bounds steps even
	// for a tiny route. The explicit bound guards floating-point edge cases.
	for i := 0; remaining > 0 && i < 16; i++ {
		target := r.path[r.pathTo]
		d := distance(e.Position, target)
		if d > 0 {
			dx, dy := target.X-e.Position.X, target.Y-e.Position.Y
			if dx != 0 || dy != 0 {
				e.Heading = normalized(math.Atan2(dx, dy) * 180 / math.Pi)
			}
		}
		if d > remaining {
			e.Position = Vec3{e.Position.X + (target.X-e.Position.X)*remaining/d,
				e.Position.Y + (target.Y-e.Position.Y)*remaining/d,
				e.Position.Z + (target.Z-e.Position.Z)*remaining/d}
			return
		}
		e.Position = target
		r.pathTo = (r.pathTo + 1) % len(r.path)
		remaining -= d
	}
}

func (w *World) snapshotLocked() Snapshot {
	s := Snapshot{Tick: w.tick, Entities: make([]SimEntity, 0, len(w.entities))}
	for _, r := range w.entities {
		e := r.entity
		for _, seat := range r.cabin {
			if seat.Actor != "" {
				e.Seats = append(e.Seats, seat)
			}
		}
		s.Entities = append(s.Entities, e)
	}
	sort.Slice(s.Entities, func(i, j int) bool { return s.Entities[i].ID < s.Entities[j].ID })
	return s
}

// Snapshot returns a copy, ordered by entity ID and free of lease tokens.
func (w *World) Snapshot() Snapshot {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.snapshotLocked()
}

// Step advances the authoritative simulated world by exactly TickInterval.
func (w *World) Step() Snapshot {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.tick++
	for _, r := range w.entities {
		switch r.entity.SimKind {
		case SimVehicle:
			r.drive(w.tick)
		case NPC:
			r.walk()
		}
	}
	return w.snapshotLocked()
}
