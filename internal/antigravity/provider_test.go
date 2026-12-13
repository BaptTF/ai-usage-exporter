package antigravity

import (
	"bytes"
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BaptTF/ai-usage-exporter/internal/collector"
	"github.com/BaptTF/ai-usage-exporter/internal/provider"
)

const usage = `{
	"status":"SUCCESS","response":"ignored","usage":{"total_tokens":1234},
	"command":{"name":"usage","data":{"groups":[
		{"name":"Gemini Models","buckets":[
			{"window":"weekly","remaining_fraction":0,"reset_time":"2030-05-01T12:15:00Z"},
			{"window":"5h","remaining_fraction":0.99,"disabled":true}
		]},
		{"name":"Claude and GPT models","buckets":[
			{"window":"weekly","remaining_fraction":0.625},
			{"window":"5h","remaining_fraction":1,"reset_time":"1970-01-01T00:00:00Z"}
		]}
	]}}
}`

func TestUsage(t *testing.T) {
	qs, partial, err := parseUsage([]byte(usage))
	if err != nil || partial || len(qs) != 4 {
		t.Fatalf("quotas=%+v partial=%t err=%v", qs, partial, err)
	}
	for i, want := range []struct {
		group    string
		window   string
		used     float64
		severity int
	}{
		{"gemini", "weekly", 1, 2},
		{"gemini", "rolling_5h", 0, -1},
		{"claude_gpt", "weekly", 0.375, 0},
		{"claude_gpt", "rolling_5h", 0, 0},
	} {
		q := qs[i]
		if q.Quota != want.group || q.Window != want.window || q.UsedRatio != want.used ||
			q.ElapsedRatio != nil || q.DryDays != nil {
			t.Errorf("quota[%d]=%+v", i, q)
		}
		if want.severity == -1 {
			if !q.Disabled || q.Severity != nil {
				t.Errorf("disabled bucket has severity: %+v", q)
			}
		} else if q.Disabled || q.Severity == nil || *q.Severity != want.severity {
			t.Errorf("wrong severity: %+v", q)
		}
		if i == 0 && q.ResetAt.Format(time.RFC3339) != "2030-05-01T12:15:00Z" ||
			i != 0 && !q.ResetAt.IsZero() {
			t.Errorf("quota[%d] reset = %s", i, q.ResetAt)
		}
	}
}

func TestUnsupportedGroupsAndOptionalResets(t *testing.T) {
	raw := strings.Replace(usage, "Claude and GPT models", "untrusted-group", 1)
	raw = strings.Replace(raw, "2030-05-01T12:15:00Z", "invalid", 1)
	qs, partial, err := parseUsage([]byte(raw))
	if err != nil || !partial || len(qs) != 2 || qs[0].Quota != "gemini" || !qs[0].ResetAt.IsZero() {
		t.Fatalf("quotas=%+v partial=%t err=%v", qs, partial, err)
	}
}

func TestInvalidUsage(t *testing.T) {
	for _, raw := range []string{
		"", "{}", `{"response":"summary"}`, usage + "{}",
		strings.Replace(usage, `"usage","data"`, `"other","data"`, 1),
		strings.Replace(usage, `"SUCCESS"`, `"ERROR"`, 1),
		strings.Replace(usage, `"remaining_fraction":0,`, "", 1),
		strings.Replace(usage, "0.625", "1.1", 1),
		strings.Replace(usage, "0.625", "-0.3", 1),
		strings.Replace(usage, "0.625", "null", 1),
		strings.Replace(usage, `"5h"`, `"weekly"`, 1),
	} {
		if _, _, err := parseUsage([]byte(raw)); err == nil {
			t.Errorf("accepted invalid report: %s", raw)
		}
	}
}

func TestFileObservationAndFailures(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private-filename")
	var logs bytes.Buffer
	p := NewProvider(path)
	c, err := collector.New([]provider.Provider{p}, nil, log.New(&logs, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if c.CollectOnce(ctx).Subscriptions[0].Collection.Success {
		t.Fatal("missing file reported as success")
	}
	write := func(body string, observed time.Time) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, observed, observed); err != nil {
			t.Fatal(err)
		}
	}
	first := time.Now().Add(-3 * time.Minute).Truncate(time.Second)
	write(usage, first)
	for range 2 {
		s := c.CollectOnce(ctx).Subscriptions[0]
		if !s.Collection.Success || !s.Collection.LastSuccess.Equal(first) || len(s.Quotas) != 4 ||
			s.Name != "personal" || s.Provider != "antigravity" || s.MonthlyCostUSD != nil {
			t.Fatalf("unexpected subscription: %+v", s)
		}
	}
	for _, invalid := range []struct {
		body string
		at   time.Time
	}{
		{usage, time.Now().Add(-maxAge - time.Minute)},
		{usage, time.Now().Add(time.Hour)},
		{"private-error-message", time.Now()},
		{strings.Repeat("a", maxBytes+1), time.Now()},
	} {
		write(invalid.body, invalid.at)
		s := c.CollectOnce(ctx).Subscriptions[0]
		if s.Collection.Success || !s.Collection.LastSuccess.Equal(first) || len(s.Quotas) != 4 {
			t.Fatalf("bad report overwrote valid subscription: %+v", s)
		}
	}
	if strings.Contains(logs.String(), "private-") {
		t.Fatal("logged snapshot path or contents")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if p.Collect(cancelled)[0].Err != context.Canceled {
		t.Fatal("ignored context cancellation")
	}
}
