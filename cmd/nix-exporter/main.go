package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"os/user"
	"path"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/canta-9142/nix-exporter/internal/host"
	"github.com/canta-9142/nix-exporter/internal/httpapi"
	"github.com/canta-9142/nix-exporter/internal/monitor"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(logger); err != nil {
		logger.Error("exporter stopped", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	var config host.Config
	address := flag.String("listen-address", "127.0.0.1", "address on which to listen")
	port := flag.Int("port", 9110, "HTTP port")
	interval := flag.Duration("poll-interval", 2*time.Second, "interval between host observations")
	buildGroup := flag.String("build-users-group", "nixbld", "configured Nix build group; empty when unused")
	daemonUser := flag.String("daemon-user", "root", "configured Nix daemon user")
	flag.StringVar(&config.Nix, "nix", "", "path to nix for optional derivation name lookup")
	flag.BoolVar(&config.CgroupOnly, "cgroup-only", false, "use only build-specific cgroups")
	flag.BoolVar(&config.RequireCgroups, "require-cgroups", false, "report collection failure if cgroup v2 is unavailable")
	flag.Func("cgroup-root", "additional trusted cgroup v2 parent (repeatable)", func(value string) error {
		if !strings.HasPrefix(value, "/") || path.Clean(value) != value {
			return fmt.Errorf("expected an absolute path within the cgroup hierarchy")
		}
		config.CgroupRoots = append(config.CgroupRoots, value)
		return nil
	})
	flag.Parse()
	if flag.NArg() > 0 || *port < 1 || *port > 65535 || *interval < 100*time.Millisecond || *interval > time.Hour {
		return errors.New("expected no positional arguments, a port from 1 to 65535 and a polling interval from 100ms to 1h")
	}
	if *buildGroup != "" && !config.CgroupOnly {
		group, err := user.LookupGroup(*buildGroup)
		if err != nil {
			return fmt.Errorf("resolve build-users-group: %w", err)
		}
		gid, err := strconv.ParseUint(group.Gid, 10, 32)
		if err != nil || gid == 0 {
			return fmt.Errorf("build-users-group must have a nonzero numeric GID")
		}
		config.BuildGID = &gid
	}
	daemon, err := user.Lookup(*daemonUser)
	if err != nil {
		return fmt.Errorf("resolve daemon user: %w", err)
	}
	config.DaemonUID, err = strconv.ParseUint(daemon.Uid, 10, 32)
	if err != nil {
		return fmt.Errorf("parse daemon UID: %w", err)
	}

	listener, err := net.Listen("tcp", net.JoinHostPort(*address, strconv.Itoa(*port)))
	if err != nil {
		return err
	}
	defer listener.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	state := monitor.New(3 * *interval)
	server := &http.Server{
		Handler:           httpapi.New(state.Snapshot),
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	go state.Run(ctx, host.New(config), *interval, logger)
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	logger.Info("listening", "address", listener.Addr())
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return server.Shutdown(shutdown)
	}
}
