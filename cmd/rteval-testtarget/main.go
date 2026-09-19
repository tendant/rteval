// Command rteval-testtarget runs the in-repo mock live agent.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"

	"github.com/tendant/rteval/testtarget"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:9000", "listen address")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	srv := testtarget.New(testtarget.DefaultConfig())
	srv.Logf = log.Printf
	bound, err := srv.ListenAndServe(ctx, *addr)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("rteval-testtarget listening on ws://%s/\n", bound)
	fmt.Println("override behaviour per connection with query params, e.g. ?stop_latency=500ms")
	<-ctx.Done()
}
