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
		case "package", "sign", "catalog":
			return packageCommand(args, stdout, stderr)
		case "verify-source":
			return verifySource(args[1:], stdout, stderr)
		case "simulate":
			if err := simulate(args[1:], stdout, stderr); err != nil {
				fmt.Fprintln(stderr, err)
				return 1
			}
			return 0
		case "validate":
			return packagecheck.Run("ollinone-dev validate", args[1:], stdout, stderr)
		}
	}
	fmt.Fprintln(stderr, `usage: ollinone-dev simulate [-app-port PORT]
       ollinone-dev validate [-previous DIR] DIR
       ollinone-dev package -key KEY -out NEW_DIR DIR
       ollinone-dev sign -key KEY DIR
       ollinone-dev catalog -key KEY -source official|community -authors JSON REPO
       ollinone-dev verify-source -source official|community -public-key BASE64 REPO`)
	return 2
}
