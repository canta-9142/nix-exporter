// Package host observes builders in the Linux procfs and cgroup v2 hierarchy.
package host

import (
	"context"
	"crypto/sha256"
	"fmt"
	"math"
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/canta-9142/nix-exporter/internal/monitor"
)

type Config struct {
	BuildGID       *uint64
	DaemonUID      uint64
	CgroupOnly     bool
	RequireCgroups bool
	CgroupRoots    []string
	Nix            string
}

type Collector struct {
	config  Config
	proc    string
	cgroups string
	names   map[string]nameLookup
}

func New(config Config) *Collector {
	return &Collector{
		config: config, proc: "/proc", cgroups: "/sys/fs/cgroup",
		names: make(map[string]nameLookup),
	}
}

func opaqueID(boot, source string, first, second uint64) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s:%s:%d:%d", boot, source, first, second))
	return fmt.Sprintf("%x", sum[:16])
}

func (c *Collector) Collect(ctx context.Context) ([]monitor.Build, error) {
	if c.config.BuildGID == nil && !c.config.CgroupOnly {
		return nil, fmt.Errorf("no build-users-group configured; use --cgroup-only for an explicitly supported cgroup deployment")
	}
	if err := c.visibleProc(); err != nil {
		return nil, err
	}
	bootData, err := os.ReadFile(path.Join(c.proc, "sys/kernel/random/boot_id"))
	if err != nil {
		return nil, err
	}
	boot := strings.TrimSpace(string(bootData))
	if boot == "" {
		return nil, fmt.Errorf("missing boot ID")
	}
	enabled, problem := c.hasCgroups()
	roots := make(map[string]bool)
	if enabled {
		roots, problem = c.cgroupRoots()
	}
	processes, daemons, err := c.readProcesses(ctx)
	if err != nil {
		problem = err
	}
	if enabled {
		for _, p := range daemons {
			group, err := c.readCgroup(p.pid)
			if err != nil {
				if !processGone(err) {
					problem = err
				}
				continue
			}
			if group != "/" {
				if _, exists := roots[group]; !exists {
					roots[group] = false
				}
			}
			if path.Base(group) == "supervisor" && path.Dir(group) != "/" {
				parent := path.Dir(group)
				if _, exists := roots[parent]; !exists {
					roots[parent] = false
				}
			}
		}
	}

	groups, err := c.scanCgroups(ctx, roots, boot)
	if err != nil {
		problem = err
	}
	builds := make([]monitor.Build, 0, len(groups))
	if c.config.BuildGID != nil && !c.config.CgroupOnly {
		var fallback []monitor.Build
		fallback, err = c.findBuilders(ctx, processes, daemons, groups, roots, enabled, boot)
		if err != nil {
			problem = err
		}
		builds = append(builds, fallback...)
	}
	for _, build := range groups {
		builds = append(builds, build)
	}
	c.addNames(ctx, builds)
	return builds, problem
}

func (c *Collector) readProcesses(ctx context.Context) ([]process, map[int]process, error) {
	daemons := make(map[int]process)
	entries, err := os.ReadDir(c.proc)
	if err != nil {
		return nil, daemons, err
	}
	processes := make([]process, 0, len(entries))
	var problem error
	for _, entry := range entries {
		if ctx.Err() != nil {
			return processes, daemons, ctx.Err()
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 || !entry.IsDir() {
			continue
		}
		p, err := c.readStat(pid)
		if err != nil {
			if !processGone(err) {
				problem = err
			}
			continue
		}
		if !p.alive() {
			continue
		}
		processes = append(processes, p)
		isDaemon, err := c.isDaemon(p)
		if err != nil && !processGone(err) {
			problem = err
		}
		if isDaemon {
			daemons[p.pid] = p
		}
	}
	return processes, daemons, problem
}

func (c *Collector) isDaemon(p process) (bool, error) {
	switch p.comm {
	case "nix-daemon", "nix", "nix-store":
	default:
		return false, nil
	}
	data, err := c.procFile(p.pid, "status")
	if err != nil {
		return false, err
	}
	uid, _, err := readIDs(data)
	if err != nil || uid != c.config.DaemonUID {
		return false, err
	}
	if p.comm != "nix-daemon" {
		data, err = c.procFile(p.pid, "cmdline")
		if err != nil {
			return false, err
		}
		args := strings.Split(string(data), "\x00")
		foregroundDaemon := len(args) > 1 && args[1] == "daemon"
		daemonWithOptions := hasArg(args, "daemon") && (hasArg(args, "--stdio") || hasArg(args, "--daemon"))
		if p.comm == "nix" && !foregroundDaemon && !daemonWithOptions {
			return false, nil
		}
		if p.comm == "nix-store" && !(hasArg(args, "--serve") && hasArg(args, "--write")) {
			return false, nil
		}
	}
	current, err := c.readStat(p.pid)
	return current.start == p.start && current.comm == p.comm && current.alive(), err
}

func hasArg(args []string, want string) bool {
	for _, arg := range args {
		if arg == want {
			return true
		}
	}
	return false
}

func (c *Collector) findBuilders(ctx context.Context, processes []process, daemons map[int]process, groups map[string]monitor.Build, roots map[string]bool, enabled bool, boot string) ([]monitor.Build, error) {
	// Linux exports USER_HZ=100 on both supported architectures.
	var uptime float64
	if data, err := os.ReadFile(path.Join(c.proc, "uptime")); err == nil {
		fmt.Sscan(string(data), &uptime)
	}
	var builds []monitor.Build
	var problem error
	seenGroups := make(map[string]bool)
	for _, p := range processes {
		if ctx.Err() != nil {
			return builds, ctx.Err()
		}
		parent, ok := daemons[p.ppid]
		if !ok {
			continue
		}
		build, group, err := c.readBuilder(p, parent, enabled, boot, uptime)
		if err != nil && !processGone(err) {
			problem = err
		}
		if build.ID == "" {
			continue
		}
		if group = cgroupFor(group, roots); group != "" {
			if observed, ok := groups[group]; ok {
				if !seenGroups[group] {
					observed.ElapsedSeconds = build.ElapsedSeconds
				} else {
					observed.ElapsedSeconds = nil
				}
				seenGroups[group] = true
				groups[group] = observed
			}
			continue
		}
		builds = append(builds, build)
	}
	return builds, problem
}

func (c *Collector) readBuilder(p, parent process, enabled bool, boot string, uptime float64) (monitor.Build, string, error) {
	data, err := c.procFile(p.pid, "status")
	if err != nil {
		return monitor.Build{}, "", err
	}
	uid, gid, err := readIDs(data)
	if err != nil || uid == 0 || uid == c.config.DaemonUID || gid != *c.config.BuildGID {
		return monitor.Build{}, "", err
	}
	var group string
	if enabled {
		group, err = c.readCgroup(p.pid)
		if err != nil {
			return monitor.Build{}, "", err
		}
	}
	currentParent, err := c.readStat(parent.pid)
	if err != nil || currentParent.start != parent.start || !currentParent.alive() {
		return monitor.Build{}, "", err
	}
	current, err := c.readStat(p.pid)
	if err != nil || current.start != p.start || current.ppid != p.ppid || !current.alive() {
		return monitor.Build{}, "", err
	}
	build := monitor.Build{ID: opaqueID(boot, "procfs", uint64(p.pid), p.start), Source: "procfs"}
	if elapsed := uptime - float64(p.start)/100; uptime > 0 && elapsed >= 0 {
		elapsed = math.Round(elapsed*100) / 100
		build.ElapsedSeconds = &elapsed
	}
	return build, group, nil
}
