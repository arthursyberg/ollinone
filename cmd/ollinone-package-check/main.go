// Command ollinone-package-check runs the same App Package checks as the Hub
// and the Community Source, so App Authors can find problems before they
// publish.
//
// Usage:
//
//	ollinone-package-check [-previous DIR] DIR
//
// DIR is an App Package: a folder holding ollinone.yaml and the icon and
// screenshots it names. With -previous, the package is also checked as an
// update of the earlier version in that folder: same App, and a data version
// that has not decreased. It exits 0 when every check passes, 1 when a check
// fails, and 2 on a usage error or when the previous version does not
// pass its own checks.
package main

import (
	"io"
	"os"

	"github.com/arthursyberg/OllinOne/internal/packagecheck"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	return packagecheck.Run("ollinone-package-check", args, stdout, stderr)
}
