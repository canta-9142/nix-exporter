package host

import (
	"context"
	"os/exec"
	"path"
	"strings"
	"time"

	"github.com/canta-9142/nix-exporter/internal/monitor"
)

type nameLookup struct {
	name  string
	retry time.Time
}

func (c *Collector) addNames(ctx context.Context, builds []monitor.Build) {
	if c.config.Nix == "" {
		return
	}
	now := time.Now()
	next := make(map[string]nameLookup)
	remaining := 4
	for i := range builds {
		hash := builds[i].DerivationHash
		if hash == "" {
			continue
		}
		cached, ok := next[hash]
		if !ok {
			cached = c.names[hash]
		}
		if cached.name == "" && !now.Before(cached.retry) && remaining > 0 && ctx.Err() == nil {
			lookupCtx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
			cmd := exec.CommandContext(lookupCtx, c.config.Nix, "--extra-experimental-features", "nix-command",
				"store", "path-from-hash-part", "--store", "daemon", hash)
			cmd.WaitDelay = 100 * time.Millisecond
			out, err := cmd.Output()
			cancel()
			if err == nil {
				cached.name = derivationName(hash, strings.TrimSpace(string(out)))
			}
			cached.retry = now.Add(time.Minute)
			remaining--
		}
		next[hash] = cached
		builds[i].Name = cached.name
	}
	c.names = next
}

func derivationName(hash, storePath string) string {
	if !path.IsAbs(storePath) || strings.ContainsAny(storePath, "\r\n") {
		return ""
	}
	base, ok := strings.CutPrefix(path.Base(storePath), hash+"-")
	if !ok {
		return ""
	}
	name, ok := strings.CutSuffix(base, ".drv")
	if !ok {
		return ""
	}
	return name
}
