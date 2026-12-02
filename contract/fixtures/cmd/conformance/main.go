// Command conformance is the thin CLI over the case suite (§5.6 step 5):
// a shell around `go test` that forwards --target/--fixture/--evidence-dir
// to the suite TestMain — not a second engine.
//
//	conformance --target cloud-baseline [go test flags] [packages]
//	conformance --target targets/cloud-baseline.yaml --fixture 'exchange.*' ./internal/cases/...
//
// It is equivalent to:
//
//	go test -count=1 <packages> -args --target <t> --fixture <g> --evidence-dir <d>
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

func main() {
	var (
		target      = flag.String("target", "", "target descriptor name or path (§1.2)")
		fixture     = flag.String("fixture", "", "case-ID glob (§5.6)")
		evidenceDir = flag.String("evidence-dir", "", "override the per-run evidence directory")
	)
	flag.Usage = func() {
		fmt.Fprint(flag.CommandLine.Output(), `usage: conformance [flags] [go test flags] [packages]

Thin wrapper over the suite TestMain (§5.6): forwards --target/--fixture/
--evidence-dir and runs "go test -count=1". Packages default to
./internal/cases/....
`)
		flag.PrintDefaults()
	}
	flag.Parse()

	packages := flag.Args()
	if len(packages) == 0 {
		packages = []string{"./internal/cases/..."}
	}

	args := []string{"test", "-count=1", "-v"}
	args = append(args, packages...)
	args = append(args, "-args")
	if *target != "" {
		args = append(args, "--target="+*target)
	}
	if *fixture != "" {
		args = append(args, "--fixture="+*fixture)
	}
	if *evidenceDir != "" {
		args = append(args, "--evidence-dir="+*evidenceDir)
	}

	fmt.Fprintf(os.Stderr, "conformance: go %s\n", strings.Join(args, " "))
	cmd := exec.Command("go", args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			os.Exit(ee.ExitCode())
		}
		fmt.Fprintln(os.Stderr, "conformance:", err)
		os.Exit(1)
	}
}
