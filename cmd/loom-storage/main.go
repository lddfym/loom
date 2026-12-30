package main

import (
	"flag"
	"log"
	"net/http"
	"os"
	"time"

	"loom/internal/storage"
)

func main() {
	publisher := flag.Bool("publish-mcp", false, "serve publish_file over stdio")
	addr := flag.String("listen", "127.0.0.1:7332", "storage address")
	dir := flag.String("dir", "loom-data", "private storage directory")
	records := flag.Int64("record-bytes", 128<<20, "record high watermark")
	files := flag.Int64("artifact-bytes", 1<<30, "artifact high watermark")
	flag.Parse()
	if *publisher {
		if err := storage.ServePublisher(os.Stdin, os.Stdout, os.Getenv("LOOM_STORAGE_URL"), os.Getenv("LOOM_UPLOAD_GRANT")); err != nil {
			log.Fatal(err)
		}
		return
	}
	s, err := storage.Open(*dir, os.Getenv("LOOM_STORAGE_TOKEN"), os.Getenv("LOOM_WEB_ORIGIN"), *records, *files)
	if err != nil {
		log.Fatal(err)
	}
	srv := http.Server{Addr: *addr, Handler: s, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: time.Minute}
	log.Fatal(srv.ListenAndServe())
}
