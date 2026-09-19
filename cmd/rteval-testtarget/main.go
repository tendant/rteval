// Command rteval-testtarget runs the in-repo mock live agent. It serves
// the reference protocol at / and an imitation of OpenAI's GPT-Live
// protocol at /live; both share one behaviour engine.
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

	bound, err := testtarget.ListenAndServe(ctx, *addr, testtarget.Handler(testtarget.DefaultConfig(), log.Printf))
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("rteval-testtarget listening: ws://%s/ (reference protocol), ws://%s/live (GPT-Live imitation)\n", bound, bound)
	fmt.Println("override behaviour per connection with query params, e.g. ?stop_latency=500ms")
	<-ctx.Done()
}
