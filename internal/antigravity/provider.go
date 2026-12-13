// Package antigravity reads snapshots produced by the official "agy usage --json"
// command. The exporter needs neither the CLI nor access to the Google profile.
package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/BaptTF/ai-usage-exporter/internal/budget"
	"github.com/BaptTF/ai-usage-exporter/internal/provider"
	"github.com/BaptTF/ai-usage-exporter/internal/snapshot"
)

const (
	subscription = "personal"
	maxBytes     = 1 << 20
	maxAge       = 10 * time.Minute
)

type Provider struct {
	path string
}

func NewProvider(path string) *Provider   { return &Provider{path: path} }
func (*Provider) Name() string            { return "antigravity" }
func (*Provider) Subscriptions() []string { return []string{subscription} }

func (p *Provider) Collect(ctx context.Context) []provider.Result {
	start := time.Now()
	res := provider.Result{Subscription: subscription}
	body, observed, err := p.read(ctx)
	if err == nil {
		res.Data.Quotas, res.Partial, err = parseUsage(body)
		if res.Partial {
			res.Diagnostic = "unsupported Antigravity quota group, window or reset"
		}
	}
	res.Err = err
	res.ObservedAt = observed
	res.Duration = time.Since(start)
	return []provider.Result{res}
}

func (p *Provider) read(ctx context.Context) ([]byte, time.Time, error) {
	if err := ctx.Err(); err != nil {
		return nil, time.Time{}, err
	}
	// The producer atomically renames a regular file. Never block a poll on a
	// pipe or read a symlink, and stat the open file, not its replacement.
	f, err := os.OpenFile(p.path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, time.Time{}, errors.New("Antigravity snapshot unavailable")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > maxBytes {
		return nil, time.Time{}, errors.New("invalid Antigravity snapshot file")
	}
	if age := time.Since(info.ModTime()); age < -time.Minute || age > maxAge {
		return nil, time.Time{}, errors.New("Antigravity observation outside freshness window")
	}
	body, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || int64(len(body)) != info.Size() {
		return nil, time.Time{}, errors.New("incomplete Antigravity snapshot")
	}
	return body, info.ModTime(), ctx.Err()
}

type group struct {
	Name    string `json:"name"`
	Buckets []struct {
		Window    string   `json:"window"`
		Disabled  bool     `json:"disabled"`
		Remaining *float64 `json:"remaining_fraction"`
		Reset     string   `json:"reset_time"`
	} `json:"buckets"`
}

func parseUsage(body []byte) ([]snapshot.Quota, bool, error) {
	var report struct {
		Status  string `json:"status"`
		Command struct {
			Name string `json:"name"`
			Data struct {
				Groups []group `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	if json.Unmarshal(body, &report) != nil || report.Command.Name != "usage" || !strings.EqualFold(report.Status, "success") {
		return nil, false, errors.New("invalid Antigravity usage report")
	}

	var quotas []snapshot.Quota
	seen := make(map[[2]string]bool)
	partial := false
	for _, g := range report.Command.Data.Groups {
		var kind string
		switch strings.ToLower(strings.TrimSpace(g.Name)) {
		case "gemini models", "gemini":
			kind = snapshot.QuotaGemini
		case "claude and gpt models", "claude and gpt":
			kind = snapshot.QuotaClaudeGPT
		default:
			partial = true
			continue
		}
		if len(g.Buckets) == 0 {
			return nil, false, errors.New("empty Antigravity quota group")
		}
		for _, b := range g.Buckets {
			q := snapshot.Quota{Quota: kind, Disabled: b.Disabled}
			switch b.Window {
			case "weekly":
				q.Window = snapshot.WindowWeekly
			case "5h":
				q.Window = snapshot.WindowRolling5h
			default:
				partial = true
				continue
			}
			key := [2]string{kind, q.Window}
			if seen[key] {
				return nil, false, errors.New("duplicate Antigravity quota")
			}
			seen[key] = true
			// A disabled 5h bucket can still contain a nonzero remaining_fraction.
			if !q.Disabled {
				if b.Remaining == nil || *b.Remaining < 0 || *b.Remaining > 1 {
					return nil, false, errors.New("invalid Antigravity remaining fraction")
				}
				q.UsedRatio = 1 - *b.Remaining
				severity := budget.AbsoluteLevel(int(q.UsedRatio * 100)).Severity()
				q.Severity = &severity
				if b.Reset != "" {
					if reset, err := time.Parse(time.RFC3339, b.Reset); err != nil {
						partial = true
					} else if reset.Unix() > 0 {
						q.ResetAt = reset
					}
				}
			}
			quotas = append(quotas, q)
		}
	}
	if len(quotas) == 0 {
		return nil, false, errors.New("no supported Antigravity quota")
	}
	return quotas, partial, nil
}
