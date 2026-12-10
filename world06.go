package main

import (
	"encoding/binary"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/websocket"
)

// One session for gameplay and world state. The legacy service is unchanged.
const dedicatedPath = "/v2/world"
const dedicatedHealth = "/v2/healthz"
const worldServerID = ^uint64(0) - 1
const fixtureModel uint64 = 0x1daa0fb76a94fc2c
const maxWorldFrame = (GroupMax*2 + 2) * payloadSize
const emptyGrace = 5 * time.Minute
const carLifetime = 12 * time.Second

type worldSession struct {
	traffic     *traffic13
	trafficRoom *groupRoom
	cabin       *cabin12
	sharedLease map[uint64]SimLease
	preview     *previewWorld
	seats09     map[uint64]seatObservation09
	registry    *registry08
	started     time.Time
	empty       time.Time
	cars        map[uint64]worldVehicle
	fixture     groupPose
	hasFixture  bool
	serial      uint32
	ambient     map[uint64]ambientTrack07
	nextAmbient uint32
}
type worldVehicle struct {
	data    groupPose
	expires time.Time
}
type DedicatedService struct {
	sessions     *GroupService
	extended     bool
	registryMode bool
	seatMode09   bool
	previewMode  bool
	repairMode   bool
	sharedCabin  bool
	driveLab     bool
	seatDriveLab bool
	emptyWorld   bool
	rebuild      bool
	trafficLab   bool
	worlds       map[*groupRoom]*worldSession // protected by sessions.mu
}

func NewDedicatedService() *DedicatedService {
	return &DedicatedService{sessions: NewGroupService(), worlds: make(map[*groupRoom]*worldSession)}
}
func NewExtendedService() *DedicatedService { s := NewDedicatedService(); s.extended = true; return s }
func NewRegistryService() *DedicatedService {
	s := NewDedicatedService()
	s.registryMode = true
	return s
}
func NewSeatTestService09() *DedicatedService {
	s := NewRegistryService()
	s.seatMode09 = true
	return s
}
func NewWorldPreviewService() *DedicatedService {
	s := NewSeatTestService09()
	s.previewMode = true
	return s
}

// NewEntityRepairService preserves the preview's scripted NPC, but disables
// its second synthetic vehicle: only the scoped registry car is sent.
func NewEntityRepairService() *DedicatedService {
	s := NewWorldPreviewService()
	s.repairMode = true
	return s
}

func (s *DedicatedService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	health, path, version := dedicatedHealth, dedicatedPath, "v2"
	if s.extended {
		health, path, version = "/v3/healthz", "/v3/world", "v3"
	}
	if s.registryMode {
		health, path, version = registryHealth, registryPath, "v4"
	}
	if s.seatMode09 {
		health, path, version = seatHealth09, seatPath09, "v5"
	}
	if s.previewMode {
		health, path, version = previewHealth, previewPath, "v6-preview"
	}
	if s.repairMode {
		health, path, version = repairHealth, repairPath, "v7-repair"
	}
	if s.sharedCabin {
		health, path, version = "/v8/healthz", sharedPath, "v8-shared-cabin-lab"
	}
	if s.driveLab {
		health, path, version = "/v10/healthz", drivePath, "v10-handoff-lab"
	}
	if s.seatDriveLab {
		health, path, version = seatDriveHealth, seatDrivePath, "v11-passenger-seat-lab"
	}
	if s.trafficLab {
		health, path, version = trafficHealth, trafficPath, "v9-traffic-lab"
	}
	if s.emptyWorld {
		health, path, version = emptyWorldHealth, emptyWorldPath, "v12-empty-world-drive-buffer"
	}
	if s.rebuild {
		health, path, version = rebuildHealth, rebuildPath, rebuildVersion
	}
	if r.URL.Path == health && r.Method == "GET" {
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte("VI Buddy dedicated world " + version + "\n"))
		return
	}
	if r.URL.Path != path || r.Method != "GET" {
		http.NotFound(w, r)
		return
	}
	if r.Header.Get("Origin") != groupOrigin || r.Header.Get("Sec-WebSocket-Protocol") != groupProtocol {
		http.Error(w, "Expected group launcher", http.StatusForbidden)
		return
	}
	select {
	case s.sessions.connections <- struct{}{}:
		defer func() { <-s.sessions.connections }()
	default:
		http.Error(w, "Relay is busy", http.StatusServiceUnavailable)
		return
	}
	websocket.Server{Handshake: func(c *websocket.Config, r *http.Request) error { c.Protocol = []string{groupProtocol}; return nil }, Handler: s.handle}.ServeHTTP(w, r)
}
func (s *DedicatedService) admit(hello string, now time.Time) (Code, *groupRoom, *worldSession, *groupMember, error) {
	g := s.sessions
	g.mu.Lock()
	defer g.mu.Unlock()
	// Prune empty rooms only after a short reconnect window; populated rooms
	// keep running when their creator disconnects, just like any other member.
	for code, r := range g.rooms {
		w := s.worlds[r]
		if now.After(r.ends) || (!w.empty.IsZero() && !now.Before(w.empty.Add(emptyGrace))) {
			delete(g.rooms, code)
			delete(s.worlds, r)
		}
	}
	var code Code
	var err error
	create := hello == "host"
	if create {
		code, err = NewCode()
	} else if strings.HasPrefix(hello, "join G-") {
		code, err = Parse(hello[7:])
	} else {
		err = errors.New("Invalid dedicated room request.")
	}
	if err != nil {
		return code, nil, nil, nil, err
	}
	r := g.rooms[code]
	if create {
		if len(g.rooms) >= 32 || r != nil {
			return code, nil, nil, nil, errors.New("Server is busy. Please try again shortly.")
		}
		r = &groupRoom{members: make(map[uint64]*groupMember), ends: now.Add(3 * time.Hour)}
		g.rooms[code] = r
		s.worlds[r] = &worldSession{started: now, cars: make(map[uint64]worldVehicle), ambient: make(map[uint64]ambientTrack07)}
	}
	if r == nil {
		return code, nil, nil, nil, errors.New("That dedicated room has expired.")
	}
	if len(r.members) >= GroupMax {
		return code, nil, nil, nil, errors.New("Room is full (12 players).")
	}
	// Per-room monotonic IDs are never recycled, even after reconnecting.
	w := s.worlds[r]
	if s.previewMode && w.preview == nil {
		w.preview = &previewWorld{sim: NewSim()}
	}
	if s.registryMode && w.registry == nil {
		w.registry = newRegistry08(now)
	}
	if s.seatMode09 && w.seats09 == nil {
		w.seats09 = make(map[uint64]seatObservation09)
	}
	if s.sharedCabin && w.cabin == nil {
		w.cabin = &cabin12{world: NewSim(), moving: s.driveLab, passenger: s.seatDriveLab || s.rebuild, buffered: s.emptyWorld, rebuilding: s.rebuild}
		w.sharedLease = map[uint64]SimLease{}
	}
	if s.trafficLab && w.traffic == nil {
		w.traffic = newTraffic13()
		w.trafficRoom = r
	}
	w.serial++
	m := &groupMember{id: uint64(w.serial)}
	if w.registry != nil {
		a, e := w.registry.state.Join()
		if e != nil {
			return code, nil, nil, nil, e
		}
		w.registry.actors[m.id] = a
	}
	r.members[m.id] = m
	w.empty = time.Time{}
	return code, r, w, m, nil
}
func (s *DedicatedService) remove(r *groupRoom, w *worldSession, m *groupMember, now time.Time) {
	s.sessions.mu.Lock()
	defer s.sessions.mu.Unlock()
	delete(r.members, m.id)
	delete(w.seats09, m.id)
	if w.cabin != nil {
		w.cabin.world.Disconnect(strconv.FormatUint(m.id, 10))
		delete(w.sharedLease, m.id)
	}
	if w.registry != nil {
		w.registry.leave(m)
	}
	if len(r.members) == 0 {
		w.empty = now
	}
}
func worldPacket(clip uint32, model, id uint64, seq uint32) groupPose {
	var p groupPose
	copy(p[:], "VIB6")
	binary.BigEndian.PutUint64(p[4:], id)
	binary.BigEndian.PutUint32(p[12:], seq)
	binary.BigEndian.PutUint64(p[32:], model)
	binary.BigEndian.PutUint32(p[40:], 6)
	binary.BigEndian.PutUint32(p[48:], clip)
	return p
}
func (w *worldSession) clock(now time.Time) groupPose {
	elapsed := max(int64(now.Sub(w.started)/time.Second), 0)
	second := (12*3600 + elapsed*30) % 86400 // GTA rate: one game minute per two real seconds.
	weather := []uint64{2, 3, 4}[elapsed/240%3]
	return worldPacket(248, 0x5756303500000000|(weather<<17)|uint64(second), worldServerID, uint32(elapsed))
}
func xyz(b []byte, i int) float64 {
	return float64(math.Float32frombits(binary.BigEndian.Uint32(b[i:])))
}
func (s *DedicatedService) ingest(w *worldSession, m *groupMember, b []byte, now time.Time) {
	s.sessions.mu.Lock()
	defer s.sessions.mu.Unlock()
	clip := binary.BigEndian.Uint32(b[48:])
	if s.rebuild && clip == RebuildMarker {
		if binary.BigEndian.Uint32(b[40:]) == 6 &&
			binary.BigEndian.Uint32(b[44:]) == RebuildMapSubscribe &&
			binary.BigEndian.Uint64(b[32:]) == 0 && binary.BigEndian.Uint32(b[52:]) == 0 {
			m.mapInterest = now
		}
		return
	}
	if s.rebuild && !rebuildInput(m.id, b) {
		return
	}
	if clip == EmptyWorldPolicy {
		return // Policy frames are never supplied by a room member.
	}
	if clip == TrafficControl || clip == TrafficWalker || (s.trafficLab && (clip == TrafficCar || clip == TrafficDriver)) {
		if w.traffic != nil {
			w.traffic.receive(w.trafficRoom, m, b, now)
		}
		return
	}
	if clip >= DriveMotion && clip <= sharedInput {
		if (clip == sharedInput || clip == DriveMotion) && w.cabin != nil {
			w.cabin.receive(w, m, b, now)
		}
		return
	}
	// Traffic rooms must not mint another proxy from the occupied-car feed.
	// This also rejects already-shipped X-V6 clients' legacy transmissions.
	if (s.sharedCabin || s.trafficLab) && (clip == SeatMarker09 || clip == 249) {
		return
	}
	if clip == SeatMarker09 {
		if s.seatMode09 {
			w.receiveSeat09(m, b, now)
		}
		return
	}
	if w.registry != nil && clip == 249 {
		w.registry.road(m, b, now)
		if w.preview != nil {
			car := w.registry.latest[m.id]
			if car.last.Equal(now) {
				if !s.repairMode {
					w.preview.carAt(car)
				} else if link := w.seats09[m.id]; link.car != 0 &&
					link.car != registryID|uint64(car.id) {
					// A car switch invalidates the previous binding immediately;
					// wait for the matching new driver's observation.
					w.seats09[m.id] = seatObservation09{at: now}
				}
			}
		}
		return
	}
	if s.extended && clip == ambientCar07 {
		w.observeAmbient(m, b, now)
		return
	}
	if s.extended && clip == ambientDriver07 {
		w.observeDriver(m, b, now)
		return
	}
	if clip == ambientCar07 || clip == ambientDriver07 {
		return
	}
	if clip >= 247 && clip <= 250 {
		// Clients can never supply a clock, weather or NPC frame. The only
		// permitted world-data observation is the sender's occupied car.
		if clip != 249 || m.rev == 0 || now.Sub(m.lastInput) > time.Second ||
			binary.BigEndian.Uint32(b[40:]) != 6 || binary.BigEndian.Uint32(b[52:]) != 0 ||
			binary.BigEndian.Uint64(b[32:]) == 0 {
			return
		}
		dx, dy, dz := xyz(b, 16)-xyz(m.latest[:], 16), xyz(b, 20)-xyz(m.latest[:], 20), xyz(b, 24)-xyz(m.latest[:], 24)
		if dx*dx+dy*dy+dz*dz > 144 {
			return
		}
		old, had := w.cars[m.id]
		if !had && len(w.cars) >= GroupMax {
			return
		}
		copy(old.data[:], b)
		if s.extended {
			bits := binary.BigEndian.Uint32(b[44:])
			// 0.7 accepts only the typed door visual window, not arbitrary ticks.
			if bits&0x80010000 != 0x80010000 {
				bits = 0
			}
			binary.BigEndian.PutUint32(old.data[44:], bits&0x80010003)
		}
		binary.BigEndian.PutUint64(old.data[4:], m.id)
		old.expires = now.Add(carLifetime)
		w.cars[m.id] = old
		return
	}
	m.lastInput = now
	if w.registry != nil {
		_ = w.registry.state.Observe(w.registry.actors[m.id], Vec{xyz(b, 16), xyz(b, 20), xyz(b, 24)})
	}
	m.rev++
	copy(m.latest[:], b)
	binary.BigEndian.PutUint64(m.latest[4:], m.id)
	binary.BigEndian.PutUint32(m.latest[12:], uint32(m.rev))
	// Place a single explicit, server-owned test NPC at the first usable idle
	// player position. It is not the client's ambient population.
	if !s.emptyWorld && !w.hasFixture && binary.BigEndian.Uint32(b[40:]) == 0 && clip == 0 &&
		(xyz(b, 16) != 0 || xyz(b, 20) != 0 || xyz(b, 24) != 0) {
		w.fixture = worldPacket(250, fixtureModel, worldServerID, 0)
		copy(w.fixture[16:32], b[16:32])
		rad := xyz(b, 28) * math.Pi / 180
		binary.BigEndian.PutUint32(w.fixture[16:], math.Float32bits(float32(xyz(b, 16)+2.8*math.Cos(rad)-2*math.Sin(rad))))
		binary.BigEndian.PutUint32(w.fixture[20:], math.Float32bits(float32(xyz(b, 20)+2.8*math.Sin(rad)+2*math.Cos(rad))))
		w.hasFixture = groupValidPose(w.fixture[:])
		if w.preview != nil && w.hasFixture {
			w.preview.npcAt(xyz(w.fixture[:], 16), xyz(w.fixture[:], 20), xyz(w.fixture[:], 24), xyz(w.fixture[:], 28))
		}
	}
}
func (s *DedicatedService) handle(ws *websocket.Conn) {
	defer ws.Close()
	ws.MaxPayloadBytes = 128
	_ = ws.SetDeadline(time.Now().Add(8 * time.Second))
	var hello string
	if websocket.Message.Receive(ws, &hello) != nil {
		return
	}
	code, r, w, m, e := s.admit(hello, time.Now())
	if e != nil {
		_ = websocket.Message.Send(ws, "ERR "+e.Error())
		return
	}
	defer func() { s.remove(r, w, m, time.Now()) }()
	if websocket.Message.Send(ws, "OK G-"+code.String()) != nil {
		return
	}
	done := make(chan struct{})
	defer close(done)
	go s.flush(ws, r, w, m, done)
	var lastPose, lastAsset, lastDriver, lastSeat, lastDrive, lastTraffic, lastTrafficControl, lastMapInput time.Time
	trafficCredit := float64(32)
	driveCredit := 6.0
	var lastCabinOp [7]time.Time
	for {
		_ = ws.SetReadDeadline(time.Now().Add(35 * time.Second))
		var b []byte
		if websocket.Message.Receive(ws, &b) != nil {
			return
		}
		if len(b) == 1 && b[0] == 0 {
			continue
		}
		if s.rebuild && ((len(b) >= 4 && string(b[:4]) == chatMagic) || chatSubscription(b)) {
			s.chatIn(r, m, b, time.Now())
			continue
		}
		if !groupValidPose(b) {
			return
		}
		now := time.Now()
		clip := binary.BigEndian.Uint32(b[48:])
		if clip == EmptyWorldPolicy {
			continue
		}
		gate, limit := &lastPose, 5*time.Millisecond
		if s.rebuild && clip == RebuildMarker {
			gate, limit = &lastMapInput, 400*time.Millisecond
		}
		if (s.extended || s.registryMode) && (clip == 249 || clip == ambientCar07) {
			gate, limit = &lastAsset, 2*time.Millisecond
		}
		if s.extended && clip == ambientDriver07 {
			gate, limit = &lastDriver, 20*time.Millisecond
		}
		if s.seatMode09 && clip == SeatMarker09 {
			gate, limit = &lastSeat, 20*time.Millisecond
		}
		if s.sharedCabin && clip == sharedInput {
			op := binary.BigEndian.Uint32(b[44:])
			if op == 0 || op >= uint32(len(lastCabinOp)) {
				continue
			}
			gate, limit = &lastCabinOp[op], 15*time.Millisecond
		}
		if s.driveLab && clip == DriveMotion {
			if s.emptyWorld {
				// A bounded burst permits legitimate snapshots that arrive
				// together without raising the sustained inbound rate.
				if !lastDrive.IsZero() {
					driveCredit = min(6., driveCredit+now.Sub(lastDrive).Seconds()*40.)
				}
				lastDrive = now
				if driveCredit >= 1. {
					driveCredit--
					s.ingest(w, m, b, now)
				}
				continue
			}
			gate, limit = &lastDrive, 10*time.Millisecond
		}
		if s.trafficLab && clip == TrafficControl {
			gate, limit = &lastTrafficControl, 20*time.Millisecond
		}
		if s.trafficLab && (clip == TrafficCar || clip == TrafficDriver || clip == TrafficWalker) {
			// Bounded burst: one car and one driver per observed slot.
			if !lastTraffic.IsZero() {
				trafficCredit = min(32., trafficCredit+now.Sub(lastTraffic).Seconds()*225)
			}
			lastTraffic = now
			if trafficCredit < 1 {
				continue
			}
			trafficCredit--
			s.ingest(w, m, b, now)
			continue
		}
		if !gate.IsZero() && now.Sub(*gate) < limit {
			continue
		}
		*gate = now
		s.ingest(w, m, b, now)
	}
}
func (s *DedicatedService) flush(ws *websocket.Conn, r *groupRoom, w *worldSession, self *groupMember, done <-chan struct{}) {
	defer ws.Close()
	tick := time.NewTicker(groupFlush)
	defer tick.Stop()
	seen := map[uint64]uint64{}
	var lastWorld, lastTrafficEmit, lastMarkers time.Time
	var pulse, carPulse, mapPulse uint32
	var scope Receiver
	var buf [maxWorldFrame + 2*ambientMax07*payloadSize + (GroupMax+1)*payloadSize]byte
	for {
		var now time.Time
		select {
		case <-done:
			return
		case now = <-tick.C:
		}
		if now.After(r.ends) {
			return
		}
		s.sessions.mu.Lock()
		frame := buf[:0]
		for id, m := range r.members {
			if id != self.id && m.rev > seen[id] {
				if s.rebuild && (self.rev == 0 || now.Sub(m.lastInput) > time.Second ||
					distance07(self.latest[:], m.latest[:]) > 120*120) {
					continue
				}
				frame = append(frame, m.latest[:]...)
				seen[id] = m.rev
			}
		}
		for id := range seen {
			if r.members[id] == nil {
				delete(seen, id)
			}
		}
		if s.rebuild && now.Sub(lastMarkers) >= 320*time.Millisecond {
			lastMarkers = now
			mapPulse++
			frame = rebuildMapFrames(frame, r, self, now, mapPulse)
		}
		if now.Sub(lastWorld) >= 160*time.Millisecond {
			lastWorld = now
			pulse++
			if s.emptyWorld {
				policy := worldPacket(EmptyWorldPolicy, emptyWorldEnabled, emptyWorldActorID, max(pulse, 1))
				frame = append(frame, policy[:]...)
			}
			cp := w.clock(now)
			frame = append(frame, cp[:]...)
			if w.preview != nil {
				frame = w.preview.appendFrame(frame, self, now, pulse)
			} else if w.hasFixture {
				p := w.fixture
				binary.BigEndian.PutUint32(p[12:], pulse)
				frame = append(frame, p[:]...)
			}
			if s.extended {
				frame = w.appendAmbient(frame, self, now, pulse)
			}
			if w.registry != nil && !s.repairMode && !s.trafficLab {
				carFrom := len(frame)
				frame = w.registry.appendCars(frame, self, &scope, now, pulse)
				if s.seatMode09 {
					frame = w.sendSeats09(frame, carFrom, self, now, pulse)
				}
			}
			for id, car := range w.cars {
				if !now.Before(car.expires) {
					delete(w.cars, id)
					continue
				}
				if id != self.id {
					p := car.data
					binary.BigEndian.PutUint32(p[12:], pulse)
					frame = append(frame, p[:]...)
				}
			}
		}
		if w.cabin != nil {
			carPulse++
			frame = w.cabin.frames(w, frame, self, now, carPulse)
		} else if s.repairMode && w.registry != nil {
			// A 40ms latest-state window for registry cars and their matching
			// links, independent of clock and scripted-NPC traffic. Keep the
			// car and seat in the same scoped batch, in that order.
			carPulse++
			carFrom := len(frame)
			frame = w.registry.appendCars(frame, self, &scope, now, carPulse)
			frame = w.sendSeats09(frame, carFrom, self, now, carPulse)
		}
		if w.traffic != nil && now.Sub(lastTrafficEmit) >= 80*time.Millisecond {
			lastTrafficEmit = now
			frame = w.traffic.frames(r, frame, self, now, carPulse)
		}
		var chat []byte
		if s.rebuild && len(self.chatPending) > 0 {
			chat = self.chatPending[0]
			self.chatPending[0] = nil
			self.chatPending = self.chatPending[1:]
		}
		s.sessions.mu.Unlock()
		if len(chat) > 0 {
			_ = ws.SetWriteDeadline(time.Now().Add(3 * time.Second))
			if websocket.Message.Send(ws, chat) != nil {
				return
			}
		}
		if len(frame) > 0 {
			_ = ws.SetWriteDeadline(time.Now().Add(3 * time.Second))
			if websocket.Message.Send(ws, frame) != nil {
				return
			}
		}
	}
}
