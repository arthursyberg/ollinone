// Command neighbour is another service on a machine OllinOne shares. It
// answers with an id of its own process, so a test notices a restart.
package main

import (
	"fmt"
	"net/http"
	"os"
	"time"
)

func main() {
	id := fmt.Sprintf("neighbour %d", time.Now().UnixNano())
	http.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, id) })
	if err := http.ListenAndServe(os.Args[1], nil); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
