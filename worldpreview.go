package main

import (
	"encoding/binary"
	"math"
	"time"
)

const previewPath = "/v6/world"
const previewHealth = "/v6/world-healthz"
const previewCarID = uint64(3) << 61 // distinct from registry vehicles and room actors

const repairPath = "/v7/world"
const repairHealth = "/v7/world-healthz"

type previewWorld struct {
	sim             *World
	npc, car, model uint64
	last            time.Time
	cached          Snapshot
}

func (p *previewWorld) npcAt(x, y, z, h float64) {
	if p.npc != 0 {
		return
	}
	base := Vec3{X: x, Y: y, Z: z}
	e, err := p.sim.Spawn("server", SpawnRequest{SimKind: NPC, Model: "preview-ped", Position: base, Heading: h,
		Path: []Vec3{{X: x + 3, Y: y, Z: z}, {X: x + 3, Y: y + 2, Z: z}, {X: x, Y: y + 2, Z: z}}, Speed: 1})
	if err == nil {
		p.npc = e.ID
	}
}

// Use a previously accepted registry observation. The synthesized car is a
// frozen preview, never the original car and never a seat target.
func (p *previewWorld) carAt(car localAsset08) {
	if car.id == 0 || p.car != 0 {
		return
	}
	h := car.place.Heading
	a := h * math.Pi / 180
	pos := Vec3{X: car.place.Pos[0] + 7*math.Cos(a), Y: car.place.Pos[1] + 7*math.Sin(a), Z: car.place.Pos[2]}
	e, err := p.sim.Spawn("server", SpawnRequest{SimKind: SimVehicle, Model: "preview-car", Position: pos, Heading: h})
	if err == nil {
		p.car = e.ID
		p.model = car.model
	}
}
func (p *previewWorld) appendFrame(out []byte, viewer *groupMember, now time.Time, pulse uint32) []byte {
	if p.last.IsZero() {
		p.last = now
		p.cached = p.sim.Snapshot()
	}
	if n := min(4, int(now.Sub(p.last)/TickInterval)); n > 0 {
		for i := 0; i < n; i++ {
			p.cached = p.sim.Step()
		}
		p.last = p.last.Add(time.Duration(n) * TickInterval)
		if now.Sub(p.last) > 4*TickInterval {
			p.last = now
		}
	}
	if viewer.rev == 0 || now.Sub(viewer.lastInput) > time.Second {
		return out
	}
	for _, e := range p.cached.Entities {
		x, y, z := e.Position.X-xyz(viewer.latest[:], 16), e.Position.Y-xyz(viewer.latest[:], 20), e.Position.Z-xyz(viewer.latest[:], 24)
		if x*x+y*y+z*z > 75*75 {
			continue
		}
		var frame groupPose
		switch e.ID {
		case p.npc:
			frame = worldPacket(250, fixtureModel, worldServerID, pulse)
		case p.car:
			frame = worldPacket(249, p.model, previewCarID, pulse)
		default:
			continue
		}
		for i, v := range []float64{e.Position.X, e.Position.Y, e.Position.Z, e.Heading} {
			binary.BigEndian.PutUint32(frame[16+i*4:], math.Float32bits(float32(v)))
		}
		out = append(out, frame[:]...)
	}
	return out
}
