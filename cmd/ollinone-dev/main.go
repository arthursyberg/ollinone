// SPDX-License-Identifier: MIT

// Command ollinone-dev helps App Authors prepare App Packages locally.
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/arthursyberg/OllinOne/internal/packagecheck"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "validate":
			return packagecheck.Run("ollinone-dev validate", args[1:], stdout, stderr)
		}
	}
	fmt.Fprintln(stderr, "usage: ollinone-dev validate [-previous DIR] DIR")
	return 2
}
