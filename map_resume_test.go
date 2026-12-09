package main

import (
	"errors"
	"testing"
	"time"
)

// The client reuses the existing entry protocol after the map suspended
// native samples. The fixture and passenger survive lease expiration.
func TestSharedCarResumeAfterDriverLeaseExpires(t *testing.T) {
	w := NewSim()
	car, err := w.Spawn("server", SpawnRequest{SimKind: SimVehicle, Model: "shared-cabin", SharedSeats: 2})
	if err != nil {
		t.Fatal(err)
	}
	board := func(actor string, pos Vec3) (SeatState, *SimLease) {
		t.Helper()
		cue, err := w.BeginEnterAvailable(actor, car.ID, pos)
		if err != nil {
			t.Fatal(err)
		}
		lease, err := w.FinishObservedSeat(actor, car.ID, cue.Seat, cue.Cue, true)
		if err != nil {
			t.Fatal(err)
		}
		return cue, lease
	}
	now := time.Unix(100, 0)
	prior, oldLease := board("driver", Vec3{})
	rider, _ := board("rider", Vec3{})
	pos := Vec3{X: 1}
	if err := w.PublishObservedDrive("driver", car.ID, oldLease.Token, prior.Cue, 1, pos, 0, now); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < leaseTicks+4; i++ {
		w.Step()
	}
	snapshot := w.Snapshot().Entities[0]
	if snapshot.ID != car.ID || snapshot.Controller != "" || snapshot.Speed != 0 || snapshot.Position != pos ||
		len(snapshot.Seats) != 1 || snapshot.Seats[0].Cue != rider.Cue {
		t.Fatalf("interruption altered parked car or passenger: %+v", snapshot)
	}
	now = now.Add(4 * time.Second)
	if err := w.PublishObservedDrive("driver", car.ID, oldLease.Token, prior.Cue, 2, pos, 0, now); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expired driver still controls car: %v", err)
	}
	fresh, newLease := board("driver", pos)
	if fresh.Seat != -1 || fresh.Cue == prior.Cue || newLease.Token == oldLease.Token {
		t.Fatal("did not renew driver grant")
	}
	if err := w.PublishObservedDrive("driver", car.ID, newLease.Token, fresh.Cue, 3, Vec3{X: 1.5}, 0, now); err != nil {
		t.Fatal(err)
	}
}
