package main

import (
	"errors"
	"testing"
	"time"
)

func TestBufferedDriveKeepsHighSpeedThroughBunchedDelivery(t *testing.T) {
	for _, buffered := range []bool{false, true} {
		w := NewSim()
		car, err := w.Spawn("server", SpawnRequest{SimKind: SimVehicle, Model: "fixture", SharedSeats: 2})
		if err != nil {
			t.Fatal(err)
		}
		cue, err := w.BeginEnterAvailable("driver", car.ID, Vec3{})
		if err != nil {
			t.Fatal(err)
		}
		lease, err := w.FinishObservedSeat("driver", car.ID, cue.Seat, cue.Cue, true)
		if err != nil {
			t.Fatal(err)
		}
		at := time.Unix(1000, 0)
		publish := w.PublishObservedDrive
		if buffered {
			publish = w.PublishBufferedDrive
		}
		send := func(seq uint32, x float64, t time.Duration) error {
			return publish("driver", car.ID, lease.Token, cue.Cue, seq, Vec3{X: x}, 0, at.Add(t))
		}
		if err := send(1, 0, 0); err != nil {
			t.Fatal(err)
		}
		for n := 1; n <= 240; n++ {
			// 60 m/s at regular 33 ms send cadence. The last two samples
			// in each set of three arrive 1 ms apart rather than 33 ms.
			offset := time.Duration(n) * 33 * time.Millisecond
			if n%3 == 1 {
				offset += 32 * time.Millisecond
			}
			err := send(uint32(n+1), float64(n)*1.98, offset)
			if buffered && err != nil {
				t.Fatalf("sample %d: %v", n, err)
			}
			if !buffered && n == 2 {
				if !errors.Is(err, DriveDistance) {
					t.Fatalf("legacy must reject the bunched sample, got %v", err)
				}
				break
			}
			if n%2 == 0 {
				w.Step()
			}
		}
		if !buffered {
			continue
		}
		position := w.Snapshot().Entities[0].Position.X
		if position != 240*1.98 {
			t.Fatalf("wrong endpoint %f", position)
		}
		if err := send(243, position+100, 8*time.Second); !errors.Is(err, DriveDistance) {
			t.Fatalf("large jump not rejected: %v", err)
		}
		if err := send(241, position, 8*time.Second); !errors.Is(err, ErrSequence) {
			t.Fatalf("stale sample not rejected: %v", err)
		}
		if err := send(243, position, 8*time.Second); err != nil {
			t.Fatalf("prior rejection advanced the sequence: %v", err)
		}
		if err := w.PublishBufferedDrive("passenger", car.ID, lease.Token, cue.Cue, 244, Vec3{X: position}, 0, at.Add(9*time.Second)); !errors.Is(err, DriveGrant) {
			t.Fatalf("incorrect driver accepted: %v", err)
		}
		for i := 0; i < inputTicks+1; i++ {
			w.Step()
		}
		e := w.Snapshot().Entities[0]
		if e.Position.X != position || e.Speed != 0 {
			t.Fatalf("car overshot stop: %+v", e)
		}
	}
}
