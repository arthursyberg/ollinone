// Package packagecheck shares the validation command between both CLIs.
package packagecheck

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/arthursyberg/OllinOne/pkg/apppackage"
)

func Run(command string, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(stderr)
	previous := flags.String("previous", "", "folder of the App's previous version, to check the update against")
	flags.Usage = func() {
		fmt.Fprintln(stderr, "usage:", command, "[-previous DIR] DIR")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 1 {
		flags.Usage()
		return 2
	}
	dir := flags.Arg(0)

	m, problems := apppackage.Check(os.DirFS(dir))
	if m != nil && *previous != "" {
		prev, prevProblems := apppackage.Check(os.DirFS(*previous))
		if prev == nil || len(prevProblems) != 0 {
			fmt.Fprintf(stderr, "the previous version in %s does not pass its own checks:\n%s", *previous, apppackage.FormatProblems(prevProblems))
			return 2
		}
		problems = append(problems, apppackage.CheckUpgrade(prev, m)...)
	}
	if len(problems) != 0 {
		fmt.Fprintf(stdout, "%s fails %d check(s):\n%s", dir, len(problems), apppackage.FormatProblems(problems))
		return 1
	}
	fmt.Fprintf(stdout, "%s %s passes every check\n", m.ID, m.Version)
	return 0
}
