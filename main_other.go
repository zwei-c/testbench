//go:build !windows

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "testbench desktop entrypoint is for Windows only; build with: make build-windows")
	os.Exit(1)
}
