// Command demo runs the server with made-up data, to look around in it: every
// start is a new installation in a temporary directory, which is removed at the
// end. It is a program of its own, so that the server that people install has
// no accounts with known passwords in it. What it fills in is in data.go.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"

	"github.com/aurimasniekis/go-x/buildinfo"
	"github.com/aurimasniekis/go-x/cli"
	gxconfig "github.com/aurimasniekis/go-x/config"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
)

// demoPassword is the password of every account.
const demoPassword = "demo-password"

func main() {
	cli.Main(demo, cli.WithName(config.Name+"-demo"))
}

func demo(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("demo", flag.ContinueOnError)
	fs.SetOutput(stderr)
	listen := fs.String("listen", "127.0.0.1:8098", "`address` to listen on; everyone who reaches it can sign in")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return fmt.Errorf("%w: %w", cli.ErrUsage, err)
	}
	l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", *listen)
	if err != nil {
		return err
	}
	log := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	return serve(ctx, l, log, func(url string) {
		fmt.Fprintf(stdout, "\n  %s with demo data: %s\n\n", config.Title, url)
		for _, p := range people {
			if !p.disabled {
				fmt.Fprintf(stdout, "  %-8s %s\n", p.username, p.about)
			}
		}
		fmt.Fprintf(stdout, "\n  The password of all is %s. Changes are gone after Ctrl+C.\n\n", demoPassword)
	})
}

// serve runs the server on l until ctx ends, and calls ready when the data is
// in.
func serve(ctx context.Context, l net.Listener, log *slog.Logger, ready func(url string)) (err error) {
	defer func() { _ = l.Close() }()
	dir, err := os.MkdirTemp("", config.Name+"-demo-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()

	// Browsers keep cookies by host name whatever the port. As localhost, the
	// demo does not end the session of a "make dev" on 127.0.0.1.
	addr := l.Addr().String()
	url := "http://" + addr
	if host, port, splitErr := net.SplitHostPort(addr); splitErr == nil && host == "127.0.0.1" {
		url = "http://localhost:" + port
	}
	a, err := app.New(ctx, config.Config{
		Data:      config.Data{Dir: dir},
		HTTP:      config.HTTP{Listen: addr, ExternalURL: url},
		Bootstrap: config.Bootstrap{Username: people[0].username, Password: gxconfig.NewSecret(demoPassword)},
		Features:  config.AllFeatures(),
	}, app.Options{Info: buildinfo.Info{Version: "demo"}, Log: log, Listener: l})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, a.Close()) }()

	hooks, err := receiver(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = hooks.Close() }()

	running, stop := context.WithCancel(ctx)
	ended := make(chan error, 1)
	go func() {
		ended <- a.Run(running)
		stop() // whoever still fills in data must not wait for a dead server
	}()
	if err := fill(running, "http://"+addr, url, "http://"+hooks.Addr); err != nil && ctx.Err() == nil {
		stop()
		return errors.Join(fmt.Errorf("fill in the demo data: %w", err), <-ended)
	}
	if ctx.Err() == nil {
		ready(url)
	}
	defer stop()
	return <-ended
}

// receiver is what the demo's webhooks call: one address works, one is broken.
func receiver(ctx context.Context) (*http.Server, error) {
	l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/works", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("/broken", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "out of order", http.StatusServiceUnavailable)
	})
	srv := &http.Server{Addr: l.Addr().String(), Handler: mux, ReadHeaderTimeout: requestTimeout}
	go func() { _ = srv.Serve(l) }()
	return srv, nil
}
