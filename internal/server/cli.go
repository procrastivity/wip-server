package server

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net"
	"strconv"
)

type stringList []string

func (s *stringList) String() string { return fmt.Sprint([]string(*s)) }
func (s *stringList) Set(value string) error {
	*s = append(*s, value)
	return nil
}

// Run executes the wip-server command line and returns its process exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	_ = stdout
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: wip-server init|serve|upgrade|operator [--state-dir PATH] [options]")
		return 2
	}
	var err error
	switch args[0] {
	case "init":
		err = runInit(args[1:])
	case "serve":
		err = runServe(args[1:])
	case "upgrade":
		err = runUpgrade(args[1:], stdout)
	case "operator":
		err = runOperator(args[1:], stdout)
	case "help", "--help", "-h":
		fmt.Fprintln(stderr, "usage: wip-server init|serve|upgrade|operator [--state-dir PATH] [options]")
		return 0
	default:
		fmt.Fprintf(stderr, "unknown command %q; usage: wip-server init|serve|upgrade|operator [--state-dir PATH] [options]\n", args[0])
		return 2
	}
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	return 0
}

func runInit(args []string) error {
	flags := flag.NewFlagSet("init", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	state := flags.String("state-dir", "", "private state directory")
	host := flags.String("listen-host", defaultListenHost, "backend HTTP listen host stored at initialization")
	port := flags.Int("listen-port", defaultListenPort, "backend HTTP listen port stored at initialization")
	external := flags.String("external-url", "", "external scheme and authority, such as https://wip-server.example.com")
	var proxies stringList
	flags.Var(&proxies, "trusted-proxy", "proxy IP or CIDR allowed to supply forwarded headers; repeatable")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %v", flags.Args())
	}
	stateDir, err := resolveStateDir(*state)
	if err != nil {
		return err
	}
	initial := defaultSettings()
	initial.ListenHost = *host
	initial.ListenPort = *port
	if *port != defaultListenPort || *host != defaultListenHost {
		initial.ExternalHost = netJoinHostPort(*host, *port)
	}
	if err := parseExternalURL(*external, &initial); err != nil {
		return err
	}
	initial.TrustedProxies = append([]string(nil), proxies...)
	return initialize(context.Background(), stateDir, initial)
}

func netJoinHostPort(host string, port int) string {
	if host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

func runServe(args []string) error {
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	state := flags.String("state-dir", "", "private state directory")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %v", flags.Args())
	}
	stateDir, err := resolveStateDir(*state)
	if err != nil {
		return err
	}
	return serve(context.Background(), stateDir)
}
