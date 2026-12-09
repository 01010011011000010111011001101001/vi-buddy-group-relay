// Package world implements the dedicated world's authority. It neither
// loads GTA assets nor consumes any GTA V or GTA VI native memory layout.
package main

import (
	"errors"
	"math"
	"sort"
	"sync"
	"time"
)

type Actor uint32
type EntityID uint64
type Kind uint8

const (
	Vehicle Kind = iota + 1
	Pedestrian
	Object
)
const (
	MaxPeers         = 12
	MaxWorldEntities = 256
	MaxScope         = 24
	lease            = time.Second * 2
	retention        = time.Minute
	inRange          = 100.
	outRange         = 125.
)

type Vec [3]float64
type Transform struct {
	Pos     Vec
	Heading float64
}
type Environment struct {
	SecondOfDay uint32
	Weather     uint8
}
type Entity struct {
	ID        EntityID
	Kind      Kind
	Model     uint64
	Transform Transform
	Parent    EntityID
	Seat      int8
	Owner     Actor
	Epoch     uint32
}
type Change struct {
	Op     string
	Entity Entity
}
type Batch struct {
	Revision    uint64
	Environment Environment
	Changes     []Change
}
type peer struct {
	pos   Vec
	ready bool
	view  map[EntityID]Entity
}
type entry struct {
	value      Entity
	permanent  bool
	lastInput  time.Time
	updateSeq  uint32
	ownerUntil time.Time
}
type Registry struct {
	mu        sync.Mutex
	peers     map[Actor]*peer
	entities  map[EntityID]*entry
	nextID    EntityID
	nextActor Actor
	start     time.Time
	revision  uint64
}

func New(start time.Time) *Registry {
	return &Registry{start: start, peers: map[Actor]*peer{}, entities: map[EntityID]*entry{}}
}
func (r *Registry) Join() (Actor, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.peers) >= MaxPeers || r.nextActor == ^Actor(0) {
		return 0, errors.New("room full")
	}
	r.nextActor++
	a := r.nextActor
	r.peers[a] = &peer{view: map[EntityID]Entity{}}
	return a, nil
}
func good(p Vec) bool {
	for _, v := range p {
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Abs(v) > 100000 {
			return false
		}
	}
	return true
}
func valid(t Transform) bool { return good(t.Pos) && t.Heading >= 0 && t.Heading < 360 }
func dist(a, b Vec) float64  { d, e, f := a[0]-b[0], a[1]-b[1], a[2]-b[2]; return d*d + e*e + f*f }
func (r *Registry) Observe(a Actor, pos Vec) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	p := r.peers[a]
	if p == nil || !good(pos) {
		return errors.New("invalid view origin")
	}
	p.pos, p.ready = pos, true
	for _, e := range r.entities {
		if e.value.Owner == a && dist(pos, e.value.Transform.Pos) > 60*60 {
			e.value.Owner = 0
			e.ownerUntil = time.Time{}
		}
	}
	return nil
}

// Create is a trusted server-script operation, not an action exposed to
// peers. Linked peds are created only for an existing car seat.
func (r *Registry) Create(kind Kind, model uint64, place Transform, parent EntityID, seat int8, permanent bool, now time.Time) (EntityID, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.entities) >= MaxWorldEntities || r.nextID == ^EntityID(0) || kind < Vehicle || kind > Object || model == 0 || !valid(place) {
		return 0, errors.New("invalid entity or world limit")
	}
	if parent != 0 {
		p := r.entities[parent]
		if p == nil || p.value.Kind != Vehicle || kind != Pedestrian || seat < -1 || seat > 15 || !permanent || !p.permanent {
			return 0, errors.New("invalid linked ped")
		}
		for _, e := range r.entities {
			if e.value.Parent == parent && e.value.Seat == seat {
				return 0, errors.New("seat already assigned")
			}
		}
	} else if seat != 0 {
		return 0, errors.New("seat without parent")
	}
	r.nextID++
	r.entities[r.nextID] = &entry{value: Entity{ID: r.nextID, Kind: kind, Model: model, Transform: place, Parent: parent, Seat: seat, Epoch: 1}, lastInput: now, permanent: permanent}
	return r.nextID, nil
}

// Expired leases can be acquired by another nearby peer via explicit entity
// identity, never via a coincidental match of model hash and position.
func (r *Registry) Claim(a Actor, id EntityID, epoch uint32, now time.Time) (Entity, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.expire(now)
	p := r.peers[a]
	e := r.entities[id]
	if p == nil || !p.ready || e == nil || e.value.Epoch != epoch || e.value.Parent != 0 || e.value.Kind != Vehicle || dist(p.pos, e.value.Transform.Pos) > 30*30 {
		return Entity{}, errors.New("cannot claim entity")
	}
	if e.value.Owner != 0 {
		return Entity{}, errors.New("entity already has an owner")
	}
	if e.value.Epoch == ^uint32(0) {
		return Entity{}, errors.New("lease epoch exhausted")
	}
	e.value.Owner = a
	e.value.Epoch++
	e.ownerUntil = now.Add(lease)
	e.lastInput = now
	e.updateSeq = 0
	return e.value, nil
}
func (r *Registry) Publish(a Actor, id EntityID, epoch, seq uint32, value Transform, now time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.expire(now)
	p := r.peers[a]
	e := r.entities[id]
	if p == nil || !p.ready || e == nil || e.value.Owner != a || e.value.Epoch != epoch || seq == 0 || seq <= e.updateSeq || !valid(value) || dist(p.pos, value.Pos) > 30*30 {
		return errors.New("invalid, stale, or foreign update")
	}
	// A position jump is scoped conservatively. Real physic/teleport events
	// would need separate trusted game evidence rather than this lease.
	if dist(e.value.Transform.Pos, value.Pos) > 60*60 {
		return errors.New("unverified teleport")
	}
	e.value.Transform = value
	e.updateSeq = seq
	e.lastInput = now
	e.ownerUntil = now.Add(lease)
	for _, child := range r.entities {
		if child.value.Parent == id {
			child.value.Transform = value
		}
	}
	return nil
}
func (r *Registry) Leave(a Actor) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.peers, a)
	for _, e := range r.entities {
		if e.value.Owner == a {
			e.value.Owner = 0
			e.ownerUntil = time.Time{}
		}
	}
}
func (r *Registry) Delete(id EntityID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.entities, id)
	for k, e := range r.entities {
		if e.value.Parent == id {
			delete(r.entities, k)
		}
	}
}
func (r *Registry) expire(now time.Time) {
	for id, e := range r.entities {
		if e.value.Owner != 0 && !now.Before(e.ownerUntil) {
			e.value.Owner = 0
			e.ownerUntil = time.Time{}
		}
		if !e.permanent && !now.Before(e.lastInput.Add(retention)) {
			delete(r.entities, id)
		}
	}
}
func (r *Registry) environment(now time.Time) Environment {
	elapsed := max(int64(now.Sub(r.start)/time.Second), 0)
	return Environment{SecondOfDay: uint32((12*3600 + elapsed*30) % 86400), Weather: uint8(2 + elapsed/240%3)}
}

// Deliver returns a new baseline per peer on join; thereafter scope enter,
// changes and scope exit are distinct. A scope exit does not delete the world
// entity. Caller serializes deliveries per peer on a reliable channel.
func (r *Registry) Deliver(a Actor, now time.Time) (Batch, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.expire(now)
	p := r.peers[a]
	if p == nil {
		return Batch{}, errors.New("peer disconnected")
	}
	type candidate struct {
		e Entity
		d float64
	}
	nearby := []candidate{}
	if p.ready {
		for id, e := range r.entities {
			if e.value.Parent != 0 {
				continue
			}
			d := dist(p.pos, e.value.Transform.Pos)
			limit := inRange
			if _, seen := p.view[id]; seen {
				limit = outRange
			}
			if d <= limit*limit {
				nearby = append(nearby, candidate{e.value, d})
			}
		}
	}
	sort.Slice(nearby, func(i, j int) bool {
		if nearby[i].d == nearby[j].d {
			return nearby[i].e.ID < nearby[j].e.ID
		}
		return nearby[i].d < nearby[j].d
	})
	next := map[EntityID]Entity{}
	order := []Entity{}
	for _, c := range nearby {
		if len(order) >= MaxScope {
			break
		}
		next[c.e.ID] = c.e
		order = append(order, c.e)
		children := []Entity{}
		for _, child := range r.entities {
			if child.value.Parent == c.e.ID {
				children = append(children, child.value)
			}
		}
		sort.Slice(children, func(i, j int) bool { return children[i].ID < children[j].ID })
		for _, x := range children {
			if len(order) >= MaxScope {
				break
			}
			next[x.ID] = x
			order = append(order, x)
		}
	}
	r.revision++
	b := Batch{Revision: r.revision, Environment: r.environment(now), Changes: []Change{}}
	// Remove children before parents. ID is monotonic and child always follows parent.
	removed := []Entity{}
	for id, old := range p.view {
		if _, still := next[id]; !still {
			removed = append(removed, old)
		}
	}
	sort.Slice(removed, func(i, j int) bool { return removed[i].ID > removed[j].ID })
	for _, x := range removed {
		op := "out_of_scope"
		if r.entities[x.ID] == nil {
			op = "despawn"
		}
		b.Changes = append(b.Changes, Change{op, x})
	}
	for _, e := range order {
		old, had := p.view[e.ID]
		if !had {
			b.Changes = append(b.Changes, Change{"create", e})
		} else if old != e {
			b.Changes = append(b.Changes, Change{"update", e})
		}
	}
	p.view = next
	return b, nil
}

// Exists is for bounded gateway metadata cleanup, not a spawn query.
func (r *Registry) Exists(id EntityID) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.entities[id] != nil
}
