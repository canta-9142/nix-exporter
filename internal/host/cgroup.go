package host

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"regexp"
	"strings"
	"syscall"

	"github.com/canta-9142/nix-exporter/internal/monitor"
)

const nixDaemonSlice = `/system.slice/system-nix\x2ddaemon.slice`

var (
	lixCgroup = regexp.MustCompile(`^nix-build@([0123456789abcdfghijklmnpqrsvwxyz]{32})-[0-9]+$`)
	nixCgroup = regexp.MustCompile(`^nix-build-(uid-[0-9]+|pid-[0-9]+-[0-9]+)$`)
)

func buildCgroupName(name string) (hash string, ok bool) {
	if parts := lixCgroup.FindStringSubmatch(name); parts != nil {
		return parts[1], true
	}
	return "", nixCgroup.MatchString(name)
}

func cgroupFor(group string, roots map[string]bool) string {
	for group != "" && group != "/" {
		parent := path.Dir(group)
		if _, ok := roots[parent]; ok {
			if _, ok := buildCgroupName(path.Base(group)); ok {
				return group
			}
		}
		group = parent
	}
	return ""
}

func (c *Collector) cgroupRoots() (map[string]bool, error) {
	// True means an operator explicitly configured the path.
	roots := map[string]bool{
		"/system.slice/nix-daemon.service":            false,
		"/system.slice/nix-daemon.service/supervisor": false,
	}
	entries, err := os.ReadDir(path.Join(c.cgroups, nixDaemonSlice))
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), "nix-daemon@") && strings.HasSuffix(entry.Name(), ".service") {
			group := path.Join(nixDaemonSlice, entry.Name())
			roots[group] = false
			roots[path.Join(group, "supervisor")] = false
		}
	}
	for _, root := range c.config.CgroupRoots {
		roots[root] = true
	}
	if processGone(err) {
		err = nil
	}
	return roots, err
}

func (c *Collector) readBuildCgroup(group, hash, boot string) (monitor.Build, error) {
	dir := path.Join(c.cgroups, group)
	handle, err := os.OpenRoot(dir)
	if err != nil {
		return monitor.Build{}, err
	}
	defer handle.Close()

	info, err := handle.Stat(".")
	if err != nil {
		return monitor.Build{}, err
	}
	events, err := fs.ReadFile(handle.FS(), "cgroup.events")
	if err != nil {
		return monitor.Build{}, err
	}
	current, err := os.Stat(dir)
	if err != nil || !os.SameFile(info, current) {
		return monitor.Build{}, err
	}
	for line := range strings.SplitSeq(string(events), "\n") {
		switch line {
		case "populated 0":
			return monitor.Build{}, nil
		case "populated 1":
			stat := info.Sys().(*syscall.Stat_t)
			return monitor.Build{
				ID:             opaqueID(boot, "cgroup", stat.Dev, stat.Ino),
				Source:         "cgroup",
				DerivationHash: hash,
			}, nil
		}
	}
	return monitor.Build{}, fmt.Errorf("missing populated state for %s", group)
}

func (c *Collector) scanCgroups(ctx context.Context, roots map[string]bool, boot string) (map[string]monitor.Build, error) {
	builds := make(map[string]monitor.Build)
	var problem error
	for root, required := range roots {
		entries, err := os.ReadDir(path.Join(c.cgroups, root))
		if err != nil {
			if required || !processGone(err) {
				problem = err
			}
			continue
		}
		for _, entry := range entries {
			if ctx.Err() != nil {
				return builds, ctx.Err()
			}
			hash, ok := buildCgroupName(entry.Name())
			if !entry.IsDir() || !ok {
				continue
			}
			group := path.Join(root, entry.Name())
			build, err := c.readBuildCgroup(group, hash, boot)
			if err != nil && !processGone(err) {
				problem = err
			}
			if build.ID != "" {
				builds[group] = build
			}
		}
	}
	return builds, problem
}

func (c *Collector) hasCgroups() (bool, error) {
	_, err := os.Stat(path.Join(c.cgroups, "cgroup.controllers"))
	if err == nil {
		return true, nil
	}
	if processGone(err) {
		if c.config.RequireCgroups || c.config.CgroupOnly || len(c.config.CgroupRoots) != 0 {
			return false, errors.New("the cgroup v2 hierarchy is unavailable")
		}
		return false, nil
	}
	return false, err
}
