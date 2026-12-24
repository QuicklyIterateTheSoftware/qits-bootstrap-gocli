// Command qits-bootstrap is the Go port of qits-bootstrap-cli (qits-4295): the platform's bring-up.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "qits-bootstrap: the Go port is not wired yet (qits-4295)")
	os.Exit(2)
}
