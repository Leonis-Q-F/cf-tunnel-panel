package main

import (
	"flag"
	"log"
	"net/http"
	"time"

	"cf-tunnel-panel/internal/testutil/fakecloudflare"
)

func main() {
	addr := flag.String("listen", "127.0.0.1:8787", "监听地址")
	flag.Parse()
	server := &http.Server{Addr: *addr, Handler: fakecloudflare.New(), ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(server.ListenAndServe())
}
