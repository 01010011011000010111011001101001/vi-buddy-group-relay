package main

import (
	"log"
	"net/http"
	"os"
	"time"
)

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	addr := ":" + port
	if os.Getenv("PORT") == "" {
		addr = "127.0.0.1:" + port
	}
	mux := http.NewServeMux()
	mux.Handle("/", NewGroupService())
	mux.Handle("/v2/", NewDedicatedService())
	mux.Handle("/v3/", NewExtendedService())
	mux.Handle("/v4/", NewRegistryService())
	mux.Handle("/v5/", NewSeatTestService09())
	preview := NewWorldPreviewService()
	mux.Handle(previewPath, preview)
	mux.Handle(previewHealth, preview)
	repair := NewEntityRepairService()
	mux.Handle(repairPath, repair)
	mux.Handle(repairHealth, repair)
	s := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 8192}
	log.Print("VI Buddy group relay starting")
	log.Fatal(s.ListenAndServe())
}
