package host

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/canta-9142/nix-exporter/internal/monitor"
)

const testHash = "51l6p9nh0yzj2h9hdsl8cxysk63i9sws"

func fixture(t *testing.T) *Collector {
	t.Helper()
	gid := uint64(30000)
	c := New(Config{BuildGID: &gid})
	c.proc = filepath.Join(t.TempDir(), "proc")
	c.cgroups = filepath.Join(t.TempDir(), "cgroup")
	writeFixture(t, c.proc, "self/mountinfo", "12 1 0:12 / /proc rw - proc proc rw\n")
	writeFixture(t, c.proc, "sys/kernel/random/boot_id", "test-boot\n")
	writeFixture(t, c.proc, "uptime", "100.00 20.00\n")
	return c
}

func writeFixture(t *testing.T, root, name, text string) {
	t.Helper()
	filename := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(filename), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
}

func procFixture(t *testing.T, c *Collector, pid, parent, uid, gid, start int, comm, state, group string) {
	t.Helper()
	proc := fmt.Sprintf("%d", pid)
	stat := fmt.Sprintf("%d (%s) %s %d%s %d\n", pid, comm, state, parent, strings.Repeat(" 0", 17), start)
	status := fmt.Sprintf("Uid:\t%d\t%d\t%d\t%d\nGid:\t%d\t%d\t%d\t%d\n", uid, uid, uid, uid, gid, gid, gid, gid)
	writeFixture(t, c.proc, proc+"/stat", stat)
	writeFixture(t, c.proc, proc+"/status", status)
	if group != "" {
		writeFixture(t, c.proc, proc+"/cgroup", "0::"+group+"\n")
	}
}

func collect(t *testing.T, c *Collector) []monitor.Build {
	t.Helper()
	builds, err := c.Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return builds
}

func TestProcCountsBuildersAndReusedPID(t *testing.T) {
	c := fixture(t)
	procFixture(t, c, 100, 1, 0, 0, 100, "nix-daemon", "S", "")
	procFixture(t, c, 101, 100, 30001, 30000, 200, "build ) worker", "S", "")
	procFixture(t, c, 102, 101, 30001, 30000, 300, "sleep", "S", "")
	procFixture(t, c, 103, 100, 30002, 30000, 250, "bash", "S", "")
	procFixture(t, c, 104, 100, 30003, 30000, 260, "bash", "Z", "")
	procFixture(t, c, 105, 1, 30004, 30000, 270, "bash", "S", "")
	procFixture(t, c, 106, 100, 30005, 20000, 270, "bash", "S", "")

	before := collect(t, c)
	if len(before) != 2 || before[0].ElapsedSeconds == nil || *before[0].ElapsedSeconds != 98 {
		t.Fatalf("unexpected builders: %+v", before)
	}
	procFixture(t, c, 101, 100, 30001, 30000, 400, "bash", "S", "")
	after := collect(t, c)
	if len(after) != 2 || after[0].ID == before[0].ID || after[1].ID != before[1].ID {
		t.Fatalf("PID reuse changed the wrong identities: %+v -> %+v", before, after)
	}
}

func TestCgroupAndProcCoexistWithoutDuplicates(t *testing.T) {
	c := fixture(t)
	service := nixDaemonSlice + "/nix-daemon@test.service"
	lix := service + "/nix-build@" + testHash + "-30001"
	nix := service + "/supervisor/nix-build-uid-30002"
	pid := service + "/supervisor/nix-build-pid-100-0"
	writeFixture(t, c.cgroups, "cgroup.controllers", "cpu")
	writeFixture(t, c.cgroups, lix+"/cgroup.events", "populated 1\nfrozen 0\n")
	writeFixture(t, c.cgroups, nix+"/cgroup.events", "populated 1\nfrozen 0\n")
	writeFixture(t, c.cgroups, pid+"/cgroup.events", "populated 1\nfrozen 0\n")
	writeFixture(t, c.cgroups, service+"/nix-build-uid-30009/cgroup.events", "populated 0\n")
	writeFixture(t, c.cgroups, lix+"/nix-build-uid-30010/cgroup.events", "populated 1\n")
	writeFixture(t, c.cgroups, "/user.slice/nix-build-uid-30011/cgroup.events", "populated 1\n")
	procFixture(t, c, 100, 1, 0, 0, 100, "nix-daemon", "S", service+"/supervisor")
	procFixture(t, c, 101, 100, 30001, 30000, 200, "bash", "S", lix)
	procFixture(t, c, 102, 100, 30002, 30000, 300, "bash", "S", nix+"/nested")
	procFixture(t, c, 103, 100, 30003, 30000, 350, "bash", "S", service+"/supervisor")

	builds := collect(t, c)
	sources := map[string]int{}
	var matchingHash bool
	for _, build := range builds {
		sources[build.Source]++
		if build.DerivationHash == testHash && build.ElapsedSeconds != nil {
			matchingHash = true
		}
	}
	if sources["cgroup"] != 3 || sources["procfs"] != 1 || !matchingHash {
		t.Fatalf("unexpected builders: %+v", builds)
	}

	writeFixture(t, c.cgroups, lix+"/cgroup.events", "populated 0\n")
	if builds := collect(t, c); len(builds) != 3 {
		t.Fatalf("empty cgroup still counted: %+v", builds)
	}
}

func TestEmptyAndUnobservable(t *testing.T) {
	c := fixture(t)
	if builds := collect(t, c); len(builds) != 0 {
		t.Fatalf("expected zero builds, got %+v", builds)
	}
	writeFixture(t, c.proc, "self/mountinfo", "12 1 0:12 / /proc rw - proc proc rw,hidepid=2\n")
	if _, err := c.Collect(context.Background()); err == nil {
		t.Fatal("hidden processes were reported as an empty host")
	}
	writeFixture(t, c.proc, "self/mountinfo", "12 1 0:12 / /proc rw - proc proc rw\n")
	c.config.RequireCgroups = true
	if _, err := c.Collect(context.Background()); err == nil {
		t.Fatal("missing required cgroups reported as an empty host")
	}
}

func TestCgroupOnlyWithoutDaemon(t *testing.T) {
	c := fixture(t)
	c.config = Config{CgroupOnly: true, CgroupRoots: []string{"/custom"}}
	writeFixture(t, c.cgroups, "cgroup.controllers", "cpu")
	writeFixture(t, c.cgroups, "custom/nix-build-pid-101-0/cgroup.events", "populated 1\n")
	builds := collect(t, c)
	if len(builds) != 1 || builds[0].Source != "cgroup" {
		t.Fatalf("unexpected cgroup-only observation: %+v", builds)
	}
}

func TestDerivationName(t *testing.T) {
	if name := derivationName(testHash, "/nix/store/"+testHash+"-demo-1.drv"); name != "demo-1" {
		t.Fatalf("unexpected name %q", name)
	}
	for _, storePath := range []string{"/nix/store/" + testHash + "-output", "/nix/store/other-demo.drv", testHash + "-demo.drv"} {
		if derivationName(testHash, storePath) != "" {
			t.Fatalf("accepted %q", storePath)
		}
	}
}
