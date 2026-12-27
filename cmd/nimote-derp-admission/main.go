package main

import (
	"fmt"
	"github.com/mobiledevloperlab/nimote-connect/internal/admission"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

func main() {
	if len(os.Args) == 3 && os.Args[1] == "--check-endpoints" {
		if _, err := admission.New(os.Args[2], strings.Repeat("x", 32)); err != nil {
			log.Fatal(err)
		}
		fmt.Println("admission endpoints valid")
		return
	}
	if len(os.Args) != 1 {
		log.Fatal("unexpected admission arguments")
	}
	handler, err := admission.New(os.Getenv("NIMOTE_DERP_ADMISSION_URL"), os.Getenv("NIMOTE_DERP_ADMISSION_SECRET"))
	if err != nil {
		log.Fatal(err)
	}
	address := os.Getenv("NIMOTE_DERP_ADMISSION_LISTEN")
	if address == "" {
		address = "127.0.0.1:8317"
	}
	if err := admission.ListenAddress(address); err != nil {
		log.Fatal(err)
	}
	server := &http.Server{Addr: address, Handler: handler, ReadHeaderTimeout: 2 * time.Second, ReadTimeout: 4 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 8192}
	log.Fatal(server.ListenAndServe())
}
