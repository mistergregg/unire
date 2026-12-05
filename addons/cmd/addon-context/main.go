// Command addon-context writes the Docker build context Unire uses for a set of
// add-ons from a folder of add-ons (a checkout of an add-on source repo), as a
// tar stream, so CI (and anyone) can build the same image Unire builds:
//
//	go run ./addons/cmd/addon-context ../unire-addons 3d-print cad | docker build --build-arg BASE=unire-sandbox -t test -
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mistergregg/unire/addons"
)

func main() {
	if len(os.Args) < 3 {
		fmt.Fprintln(os.Stderr, "usage: addon-context <folder of add-ons> <add-on id>...")
		os.Exit(2)
	}
	dir, ids := os.Args[1], os.Args[2:]
	list, problems := addons.Load(os.DirFS(dir), filepath.Base(dir))
	for _, p := range problems {
		fmt.Fprintln(os.Stderr, "skipped:", p)
	}
	picked := addons.Pick(list, ids)
	if len(picked) != len(ids) {
		var known []string
		for _, a := range list {
			known = append(known, a.ID)
		}
		fmt.Fprintf(os.Stderr, "unknown add-on among %s (found in %s: %s)\n", strings.Join(ids, " "), dir, strings.Join(known, " "))
		os.Exit(2)
	}
	tarball, _, err := addons.Context(picked)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	_, _ = os.Stdout.Write(tarball)
}
