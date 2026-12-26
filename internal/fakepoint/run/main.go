// Command run serves the fake SharePoint on this machine, to try spoondrive without a real one:
//
//	go run ./internal/fakepoint/run 127.0.0.1:8900
//	spoondrive login http://127.0.0.1:8900
package main

import (
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/kanggu12/spoondrive/internal/fakepoint"
)

func main() {
	at := "127.0.0.1:8900"
	if len(os.Args) > 1 {
		at = os.Args[1]
	}
	s := fakepoint.New().Sample()
	// About as far away as the real one, so that waiting feels the same.
	s.Break(fakepoint.Faults{Slow: 150 * time.Millisecond})
	// Two switches for tests from outside: one ends all sign-ins, the other gives out a new one.
	m := http.NewServeMux()
	m.Handle("/", s)
	m.HandleFunc("/fake/signout", func(http.ResponseWriter, *http.Request) { s.SignOut() })
	m.HandleFunc("/fake/cookie", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintf(w, "Cookie: FedAuth=%s\n", s.SignIn()) })
	fmt.Println("http://" + at)
	fmt.Println(http.ListenAndServe(at, m))
}
