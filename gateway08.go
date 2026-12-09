package main

import (
	"encoding/binary"
	"math"
	"sort"
	"time"
)

const registryPath = "/v4/world"
const registryHealth = "/v4/healthz"
const registryPrefix = "S-"
const registryID = uint64(1) << 61
const registryMaxCars = 10

type localAsset08 struct {
	id    EntityID
	token uint32
	model uint64
	epoch uint32
	seq   uint32
	place Transform
	last  time.Time
}
type registry08 struct {
	state  *Registry
	actors map[uint64]Actor
	latest map[uint64]localAsset08
	origin map[EntityID]uint64
}

func newRegistry08(now time.Time) *registry08 {
	return &registry08{New(now), map[uint64]Actor{}, map[uint64]localAsset08{}, map[EntityID]uint64{}}
}
func (w *registry08) leave(m *groupMember) {
	w.state.Leave(w.actors[m.id])
	delete(w.latest, m.id)
	delete(w.actors, m.id)
}
func (w *registry08) road(m *groupMember, b []byte, now time.Time) {
	a := w.actors[m.id]
	if a == 0 || m.rev == 0 || now.Sub(m.lastInput) > time.Second || distance07(b, m.latest[:]) > 12*12 ||
		binary.BigEndian.Uint32(b[40:]) != 6 || binary.BigEndian.Uint32(b[52:]) != 0 {
		return
	}
	token, model := binary.BigEndian.Uint32(b[44:]), binary.BigEndian.Uint64(b[32:])
	if token == 0 || model == 0 {
		return
	}
	p := Transform{Pos: Vec{xyz(b, 16), xyz(b, 20), xyz(b, 24)}, Heading: xyz(b, 28)}
	previous := w.latest[m.id]
	active := previous.id != 0 && previous.token == token && previous.model == model && now.Before(previous.last.Add(55*time.Second))
	if active {
		previous.seq++
		if err := w.state.Publish(a, previous.id, previous.epoch, previous.seq, p, now); err != nil {
			// An expired lease can be renewed for this same id, but only for the
			// original observation. Don't infer that an identical-looking car on
			// a different player's copy is the same entity.
			if g, e := w.state.Claim(a, previous.id, previous.epoch, now); e == nil {
				previous.epoch = g.Epoch
				previous.seq = 1
				w.latest[m.id] = previous
				if w.state.Publish(a, previous.id, previous.epoch, previous.seq, p, now) != nil {
					return
				}
			} else {
				return
			}
		}
		previous.place, previous.last = p, now
		w.latest[m.id] = previous
		return
	}
	// Keep other parked cars in the registry; each client has at most one
	// moving car. Wait for the registry to expire older entries.
	if len(w.origin) >= MaxWorldEntities {
		return
	}
	id, err := w.state.Create(Vehicle, model, p, 0, 0, false, now)
	if err != nil {
		return
	}
	g, err := w.state.Claim(a, id, 1, now)
	if err != nil {
		w.state.Delete(id)
		return
	}
	w.latest[m.id] = localAsset08{id: id, token: token, model: model, epoch: g.Epoch, place: p, last: now}
	w.origin[id] = m.id
}
func (w *registry08) appendCars(buf []byte, m *groupMember, view *Receiver, now time.Time, pulse uint32) []byte {
	a := w.actors[m.id]
	if a == 0 || m.rev == 0 || now.Sub(m.lastInput) > time.Second {
		return buf
	}
	batch, err := w.state.Deliver(a, now)
	if err != nil || view.Apply(batch) != nil {
		return buf
	}
	for id := range w.origin {
		if !w.state.Exists(id) {
			delete(w.origin, id)
		}
	}
	found := make([]Entity, 0, len(view.Visible))
	for _, e := range view.Visible {
		if e.Kind == Vehicle && w.origin[e.ID] != m.id {
			found = append(found, e)
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].ID < found[j].ID })
	for _, e := range found[:min(len(found), registryMaxCars)] {
		p := worldPacket(249, e.Model, registryID|uint64(e.ID), pulse)
		for i, v := range e.Transform.Pos {
			binary.BigEndian.PutUint32(p[16+i*4:], math.Float32bits(float32(v)))
		}
		binary.BigEndian.PutUint32(p[28:], math.Float32bits(float32(e.Transform.Heading)))
		buf = append(buf, p[:]...)
	}
	return buf
}
