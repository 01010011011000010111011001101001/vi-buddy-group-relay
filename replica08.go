package main

import "errors"

// Receiver is engine-neutral. A GTA adapter must validate what it can
// materialize first; this registry alone never creates in-game objects.
type Receiver struct {
	LastRevision uint64
	Environment  Environment
	Visible      map[EntityID]Entity
}

func (r *Receiver) Apply(b Batch) error {
	if b.Revision <= r.LastRevision || b.Environment.SecondOfDay >= 86400 || b.Environment.Weather < 2 || b.Environment.Weather > 4 || len(b.Changes) > 2*MaxScope {
		return errors.New("stale or invalid batch")
	}
	working := make(map[EntityID]Entity, len(r.Visible))
	for id, e := range r.Visible {
		working[id] = e
	}
	for _, c := range b.Changes {
		e := c.Entity
		old, seen := working[e.ID]
		switch c.Op {
		case "create", "update":
			if e.ID == 0 || e.Model == 0 || e.Kind < Vehicle || e.Kind > Object || !valid(e.Transform) || e.Epoch == 0 ||
				(c.Op == "create" && seen) || (c.Op == "update" && (!seen || e.Epoch < old.Epoch || e.Model != old.Model || e.Kind != old.Kind || e.Parent != old.Parent || e.Seat != old.Seat)) {
				return errors.New("bad entity transition")
			}
			if e.Parent != 0 {
				p, exists := working[e.Parent]
				if !exists || p.Kind != Vehicle || e.Kind != Pedestrian || e.Seat < -1 || e.Seat > 15 {
					return errors.New("missing or invalid parent")
				}
			}
			working[e.ID] = e
		case "out_of_scope", "despawn":
			if !seen {
				return errors.New("unknown removal")
			}
			for _, x := range working {
				if x.Parent == e.ID {
					return errors.New("parent removed before child")
				}
			}
			delete(working, e.ID)
		default:
			return errors.New("unknown operation")
		}
	}
	if len(working) > MaxScope {
		return errors.New("scope budget exceeded")
	}
	r.Visible, r.Environment, r.LastRevision = working, b.Environment, b.Revision
	return nil
}
