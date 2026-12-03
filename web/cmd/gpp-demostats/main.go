// gpp-demostats parses GPP's demos into the stats site's demo database.
//
//	gpp-demostats backfill [-only FILE] [-reparse] [-dry]
//	gpp-demostats show DEMO
//
// backfill walks GPP_DEMOS, links each demo to its match in GPP_DB, and parses whatever is not
// already in GPP_STATS at the current analysis version. It is idempotent and safe to run after every
// match: a second run that finds nothing new does nothing.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/Gamah/gamah-pug-plugin/web/internal/demostats"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	switch os.Args[1] {
	case "backfill":
		fs := flag.NewFlagSet("backfill", flag.ExitOnError)
		only := fs.String("only", "", "process just this demo file name")
		reparse := fs.Bool("reparse", false, "parse again even if already parsed at this version")
		dry := fs.Bool("dry", false, "say what would be done, change nothing")
		fs.Parse(os.Args[2:])
		cfg, err := configFromEnv()
		if err != nil {
			fail(err)
		}
		if err := backfill(cfg, *only, *reparse, *dry); err != nil {
			fail(err)
		}
	case "show":
		if len(os.Args) != 3 {
			usage()
		}
		f, err := os.Open(os.Args[2])
		if err != nil {
			fail(err)
		}
		t, err := demostats.Parse(f)
		f.Close()
		if err != nil {
			fail(err)
		}
		show(os.Stdout, demostats.Analyze(t, nil))
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: gpp-demostats backfill [-only FILE] [-reparse] [-dry] | show DEMO")
	os.Exit(2)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "gpp-demostats:", err)
	os.Exit(1)
}
