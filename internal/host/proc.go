package host

import (
	"errors"
	"fmt"
	"os"
	"path"
	"strconv"
	"strings"
	"syscall"
)

type process struct {
	pid   int
	ppid  int
	start uint64
	comm  string
	state string
}

func parseStat(pid int, data []byte) (process, error) {
	line := string(data)
	left, right := strings.IndexByte(line, '('), strings.LastIndexByte(line, ')')
	if left < 0 || right <= left || strings.TrimSpace(line[:left]) != strconv.Itoa(pid) {
		return process{}, fmt.Errorf("invalid stat for PID %d", pid)
	}
	fields := strings.Fields(line[right+1:])
	if len(fields) < 20 {
		return process{}, fmt.Errorf("short stat for PID %d", pid)
	}
	ppid, ppidErr := strconv.Atoi(fields[1])
	start, startErr := strconv.ParseUint(fields[19], 10, 64)
	if ppidErr != nil || ppid < 0 || startErr != nil {
		return process{}, fmt.Errorf("invalid parent or start time for PID %d", pid)
	}
	return process{pid: pid, ppid: ppid, start: start, comm: line[left+1 : right], state: fields[0]}, nil
}

func (p process) alive() bool {
	return p.state != "Z" && p.state != "X" && p.state != "x"
}

func (c *Collector) procFile(pid int, file string) ([]byte, error) {
	return os.ReadFile(path.Join(c.proc, strconv.Itoa(pid), file))
}

func (c *Collector) readStat(pid int) (process, error) {
	data, err := c.procFile(pid, "stat")
	if err != nil {
		return process{}, err
	}
	return parseStat(pid, data)
}

func readIDs(data []byte) (uid, gid uint64, err error) {
	var haveUID, haveGID bool
	for line := range strings.SplitSeq(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		switch fields[0] {
		case "Uid:":
			uid, err = strconv.ParseUint(fields[2], 10, 32)
			haveUID = err == nil
		case "Gid:":
			gid, err = strconv.ParseUint(fields[2], 10, 32)
			haveGID = err == nil
		}
	}
	if !haveUID || !haveGID {
		return 0, 0, errors.New("missing or invalid UID/GID in proc status")
	}
	return uid, gid, nil
}

func processGone(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ESRCH)
}

func (c *Collector) readCgroup(pid int) (string, error) {
	data, err := c.procFile(pid, "cgroup")
	if err != nil {
		return "", err
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if group, ok := strings.CutPrefix(line, "0::"); ok {
			if !strings.HasPrefix(group, "/") || path.Clean(group) != group {
				return "", fmt.Errorf("invalid cgroup path for PID %d", pid)
			}
			return group, nil
		}
	}
	return "", fmt.Errorf("missing cgroup v2 membership for PID %d", pid)
}

func (c *Collector) visibleProc() error {
	data, err := os.ReadFile(path.Join(c.proc, "self/mountinfo"))
	if err != nil {
		return err
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		before, after, ok := strings.Cut(line, " - ")
		fields, fs := strings.Fields(before), strings.Fields(after)
		if !ok || len(fields) < 6 || len(fs) < 3 || fields[4] != "/proc" || fs[0] != "proc" {
			continue
		}
		if fields[3] != "/" {
			return errors.New("/proc does not expose the procfs root")
		}
		var restricted bool
		var exemptGroup string
		for _, option := range strings.Split(fields[5]+","+fs[2], ",") {
			key, value, _ := strings.Cut(option, "=")
			switch key {
			case "hidepid":
				restricted = value != "0" && value != "off"
			case "gid":
				exemptGroup = value
			}
		}
		if restricted {
			if exemptGroup != "" {
				groups, err := os.Getgroups()
				if err != nil {
					return err
				}
				for _, group := range append(groups, os.Getegid()) {
					if strconv.Itoa(group) == exemptGroup {
						return nil
					}
				}
			}
			return errors.New("/proc restricts other users' processes (hidepid)")
		}
		return nil
	}
	return errors.New("cannot verify the /proc mount")
}
