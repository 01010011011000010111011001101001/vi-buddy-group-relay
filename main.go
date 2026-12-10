package main

import (
	"log"
	"net/http"
	"os"
	"time"
)

func main() {
	port := os.Getenv("PORT")
	addr := ":" + port
	if port == "" {
		addr = "127.0.0.1:8080"
	}
	m := http.NewServeMux()
	traffic := NewTrafficService()
	m.Handle(trafficPath, traffic)
	m.Handle(trafficHealth, traffic)
	drive := NewDriveLabService()
	m.Handle(drivePath, drive)
	m.Handle("/v10/healthz", drive)
	seats := NewSeatDriveLabService()
	m.Handle(seatDrivePath, seats)
	m.Handle(seatDriveHealth, seats)
	empty := NewEmptyWorldService()
	m.Handle(emptyWorldPath, empty)
	m.Handle(emptyWorldHealth, empty)
	rebuild := NewRebuildService()
	m.Handle(rebuildPath, rebuild)
	m.Handle(rebuildHealth, rebuild)
	server := &http.Server{Addr: addr, Handler: m, ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 8192}
	log.Print("SixM isolated traffic relay starting")
	log.Fatal(server.ListenAndServe())
}
