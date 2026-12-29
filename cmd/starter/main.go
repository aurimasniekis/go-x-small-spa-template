// Command starter is the server.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"strings"
	"time"
	_ "time/tzdata" // zone names work without the system's zoneinfo (distroless images)

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/buildinfo"
	"github.com/aurimasniekis/go-x/cli"
	gxconfig "github.com/aurimasniekis/go-x/config"
	"github.com/aurimasniekis/go-x/logger"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// defaultBackupsKept is how many copies the backup command keeps by default.
const defaultBackupsKept = 7

//nolint:gochecknoglobals // set by the linker
var version, commit, date string

func main() {
	cli.Main(cli.Dispatch(
		cli.Command{Name: "serve", Summary: "run the server", Run: serve},
		cli.Command{Name: "backup", Summary: "write a verified copy of the database and its manifest to <data dir>/backups and prune old ones; safe while serve runs", Run: backup},
		cli.Command{Name: "create-admin", Summary: "create an administrator; the password is read from standard input", Run: createAdmin},
		cli.Command{Name: "config", Summary: "print an example configuration file, or the environment variables with -env", Run: printConfig},
		cli.Command{Name: "openapi", Summary: "print the OpenAPI document", Run: openapi},
		cli.VersionCommand(info()),
		cli.HealthcheckCommand(healthURL()),
	), cli.WithName(config.Name))
}

func info() buildinfo.Info { return buildinfo.Read(config.Name, version, commit, date) }

// open loads the configuration and wires the server.
func open(ctx context.Context, name string, args []string, stderr io.Writer, more func(*flag.FlagSet)) (*app.App, error) {
	cfg, log, err := loadConfig(name, args, stderr, more)
	if err != nil {
		return nil, err
	}
	return app.New(ctx, cfg, app.Options{Info: info(), Log: log})
}

// loadConfig parses the flags and loads the configuration.
func loadConfig(name string, args []string, stderr io.Writer, more func(*flag.FlagSet)) (config.Config, *slog.Logger, error) {
	fs := flag.NewFlagSet(config.Name+" "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", os.Getenv(config.EnvPrefix+"_CONFIG"), "configuration `file` (default "+config.Name+".yaml, if it exists)")
	flags, err := gxconfig.RegisterFlags[config.Config](fs, config.EnvPrefix)
	if err != nil {
		return config.Config{}, nil, err
	}
	if more != nil {
		more(fs)
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return config.Config{}, nil, err
		}
		return config.Config{}, nil, fmt.Errorf("%w: %w", cli.ErrUsage, err)
	}
	optional := *path == ""
	if optional {
		*path = config.Name + ".yaml"
	}
	loaded, err := config.Load(*path, optional, flags)
	if err != nil {
		return config.Config{}, nil, err
	}
	log, _, err := logger.New(stderr, logger.Config{Level: loaded.Config.Log.Level, Format: loaded.Config.Log.Format})
	if err != nil {
		return config.Config{}, nil, err
	}
	for _, name := range loaded.UnknownEnv {
		log.Warn("unknown environment variable", "name", name)
	}
	return loaded.Config, log, nil
}

func backup(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	var dir *string
	var keep *int
	cfg, log, err := loadConfig("backup", args, stderr, func(fs *flag.FlagSet) {
		dir = fs.String("dir", "", "directory of the copies (default: backups in the data directory)")
		keep = fs.Int("keep", defaultBackupsKept, "number of newest copies to keep")
	})
	if err != nil {
		return ignoreHelp(err)
	}
	if *dir == "" {
		*dir = cfg.BackupDir()
	}
	path, err := store.Backup(ctx, cfg.DatabasePath(), *dir, *keep, time.Now(), log)
	if path != "" {
		log.Info("backup written", "file", path, "keep", *keep)
		fmt.Fprintln(stdout, path)
	}
	return err
}

func serve(ctx context.Context, args []string, _, stderr io.Writer) error {
	a, err := open(ctx, "serve", args, stderr, nil)
	if err != nil {
		return ignoreHelp(err)
	}
	return errors.Join(a.Run(ctx), a.Close())
}

func createAdmin(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	var username *string
	a, err := open(ctx, "create-admin", args, stderr, func(fs *flag.FlagSet) {
		username = fs.String("username", "admin", "name of the administrator")
	})
	if err != nil {
		return ignoreHelp(err)
	}
	defer func() { _ = a.Close() }()
	fmt.Fprintln(stderr, "Password (one line on standard input):")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	pw := strings.TrimRight(line, "\r\n")
	if pw == "" {
		return errors.New("no password given")
	}
	u, err := a.Users.Create(store.System(ctx, "cli"), identity.UserInput{Username: *username, Roles: []rbac.Role{identity.RoleAdmin}, Password: pw})
	var taken *apperr.Error
	if errors.As(err, &taken) && taken.Code == apperr.CodeAlreadyExists {
		// Without the cause, which says the same in the library's words.
		return errors.New(taken.Message)
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "created administrator %s\n", u.Username)
	return nil
}

func printConfig(_ context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet(config.Name+" config", flag.ContinueOnError)
	fs.SetOutput(stderr)
	env := fs.Bool("env", false, "describe the environment variables instead")
	if err := fs.Parse(args); err != nil {
		return ignoreHelp(fmt.Errorf("%w: %w", cli.ErrUsage, err))
	}
	if *env {
		docs, err := gxconfig.EnvDocs[config.Config](config.EnvPrefix)
		fmt.Fprint(stdout, docs)
		return err
	}
	out, err := gxconfig.ExampleYAML[config.Config]()
	_, _ = stdout.Write(out)
	return err
}

// openapi wires a server with every feature on, on a throwaway database: the
// document comes from the registered operations, so it cannot differ from what
// is served.
func openapi(ctx context.Context, _ []string, stdout, _ io.Writer) error {
	dir, err := os.MkdirTemp("", config.Name+"-openapi-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	a, err := app.New(ctx, config.Config{Data: config.Data{Dir: dir}, HTTP: config.HTTP{Listen: "localhost:8090"}, Features: config.AllFeatures()},
		app.Options{Info: buildinfo.Info{Version: "dev"}, Log: logger.Discard()})
	if err != nil {
		return err
	}
	defer func() { _ = a.Close() }()
	_, err = stdout.Write(a.Document.YAML)
	return err
}

func ignoreHelp(err error) error {
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	return err
}

// healthURL is the readiness endpoint of a server on this machine: on the
// management listener when one is set in the environment, otherwise at the
// address set there (as in the container image).
func healthURL() string {
	listen := os.Getenv(config.EnvPrefix + "_HTTP_MANAGEMENT_LISTEN")
	if listen == "" {
		listen = os.Getenv(config.EnvPrefix + "_HTTP_LISTEN")
	}
	return readyURL(listen)
}

func readyURL(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		host, port = "", "8090"
	}
	if ip, err := netip.ParseAddr(host); host == "" || (err == nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/readyz"
}
