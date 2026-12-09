package main

import (
	"encoding/binary"
	"math"
	"sort"
	"time"
)

const (
	TrafficWalker    = 241
	trafficPath      = "/v9/world"
	trafficHealth    = "/v9/healthz"
	trafficCap       = 8
	TrafficControl   = 242 // input: ready heartbeat; output: per-viewer elected source
	TrafficCar       = 251
	TrafficDriver    = 252
	trafficBase      = uint64(7) << 60
	trafficDriverBit = uint64(1) << 59
	trafficControlID = worldServerID - 4
	trafficHeartbeat = 1600 * time.Millisecond
	trafficTimeout   = 1100 * time.Millisecond
)

func NewTrafficService() *DedicatedService {
	s := NewEntityRepairService()
	s.trafficLab = true
	return s
}

type trafficCar13 struct {
	id               uint64
	bornSeq, seq     uint32
	frame            groupPose
	driver           uint64
	driverSeq        uint32
	seen, driverSeen time.Time
}
type traffic13 struct {
	source  uint64
	epoch   uint32
	next    uint64
	ready   map[uint64]time.Time
	cars    map[uint32]trafficCar13
	walkers map[uint32]trafficCar13
}

func newTraffic13() *traffic13 {
	return &traffic13{ready: map[uint64]time.Time{}, cars: map[uint32]trafficCar13{}, walkers: map[uint32]trafficCar13{}}
}
func (t *traffic13) elect(r *groupRoom, now time.Time) {
	var pick uint64
	for id, seen := range t.ready {
		m := r.members[id]
		if m == nil || now.Sub(seen) >= trafficHeartbeat || now.Sub(m.lastInput) >= trafficHeartbeat {
			delete(t.ready, id)
			continue
		}
		if id == t.source {
			pick = id
			break
		}
		if pick == 0 || id < pick {
			pick = id
		}
	}
	if pick != t.source {
		t.source = pick
		t.epoch++
		if t.epoch == 0 {
			t.epoch++
		}
		// Never assign the previous observer's IDs to similar-looking cars.
		clear(t.cars)
		clear(t.walkers)
	}
	for _, table := range []map[uint32]trafficCar13{t.cars, t.walkers} {
		for k, c := range table {
			if now.Sub(c.seen) >= trafficTimeout {
				delete(table, k)
			}
		}
	}
}
func newSeq13(a, b uint32) bool { return a-b != 0 && a-b < 0x80000000 }
func (t *traffic13) receive(r *groupRoom, m *groupMember, b []byte, now time.Time) {
	if m.rev == 0 || now.Sub(m.lastInput) >= time.Second ||
		binary.BigEndian.Uint32(b[40:]) != 6 || binary.BigEndian.Uint32(b[52:]) != 0 {
		return
	}
	marker := binary.BigEndian.Uint32(b[48:])
	model := binary.BigEndian.Uint64(b[32:])
	if marker == TrafficControl {
		if model == 1 {
			t.ready[m.id] = now
			t.elect(r, now)
		} else if model == 2 {
			delete(t.ready, m.id)
			t.elect(r, now)
		}
		return
	}
	t.elect(r, now)
	if m.id != t.source || (model == 0 && marker != TrafficDriver) || distance07(m.latest[:], b) > 70*70 {
		return
	}
	token := binary.BigEndian.Uint32(b[44:])
	seq := binary.BigEndian.Uint32(b[12:])
	if token == 0 || seq == 0 {
		return
	}
	table := t.cars
	if marker == TrafficWalker {
		table = t.walkers
	}
	c, exists := table[token]
	if marker == TrafficDriver {
		if !exists || distance07(c.frame[:], b) > 25 || (c.driverSeq != 0 && !newSeq13(seq, c.driverSeq)) {
			return
		}
		c.driver, c.driverSeq, c.driverSeen = model, seq, now
		t.cars[token] = c
		return
	}
	if marker != TrafficCar && marker != TrafficWalker {
		return
	}
	if exists {
		if !newSeq13(seq, c.seq) {
			return
		}
		if model != binary.BigEndian.Uint64(c.frame[32:]) {
			return
		}
		maxMove := 8 + 75*max(0, now.Sub(c.seen).Seconds())
		if distance07(c.frame[:], b) > maxMove*maxMove {
			return
		}
	} else {
		if len(table) >= trafficCap || t.next >= (1<<59)-1 {
			return
		}
		t.next++
		c.id = trafficBase | t.next

	}
	copy(c.frame[:], b)
	c.seq, c.seen = seq, now
	table[token] = c
}
func (t *traffic13) frames(r *groupRoom, out []byte, m *groupMember, now time.Time, pulse uint32) []byte {
	t.elect(r, now)
	if m.rev == 0 || now.Sub(m.lastInput) >= time.Second {
		return out
	}
	grant := uint64(0)
	if t.source == m.id {
		grant = 1
	}
	control := worldPacket(TrafficControl, grant, trafficControlID, pulse)
	binary.BigEndian.PutUint32(control[44:], t.epoch)
	out = append(out, control[:]...)
	if grant != 0 || t.source == 0 {
		return out
	}
	keys := make([]uint32, 0, len(t.cars))
	for k := range t.cars {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return t.cars[keys[i]].id < t.cars[keys[j]].id })
	for _, k := range keys {
		c := t.cars[k]
		if distance07(c.frame[:], m.latest[:]) > 85*85 || math.Abs(xyz(c.frame[:], 24)-xyz(m.latest[:], 24)) > 16 {
			continue
		}
		p := c.frame
		binary.BigEndian.PutUint64(p[4:], c.id)
		binary.BigEndian.PutUint32(p[12:], pulse)
		binary.BigEndian.PutUint32(p[44:], t.epoch)
		out = append(out, p[:]...)
		if c.driver != 0 && now.Sub(c.driverSeen) < trafficTimeout {
			driver := worldPacket(TrafficDriver, c.driver, c.id|trafficDriverBit, pulse)
			copy(driver[16:32], p[16:32])
			binary.BigEndian.PutUint32(driver[44:], t.epoch)
			out = append(out, driver[:]...)
		}
	}
	keys = keys[:0]
	for k := range t.walkers {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return t.walkers[keys[i]].id < t.walkers[keys[j]].id })
	for _, k := range keys {
		e := t.walkers[k]
		if distance07(e.frame[:], m.latest[:]) > 75*75 || math.Abs(xyz(e.frame[:], 24)-xyz(m.latest[:], 24)) > 12 {
			continue
		}
		p := e.frame
		binary.BigEndian.PutUint64(p[4:], e.id)
		binary.BigEndian.PutUint32(p[12:], pulse)
		binary.BigEndian.PutUint32(p[44:], t.epoch)
		out = append(out, p[:]...)
	}
	return out
}
