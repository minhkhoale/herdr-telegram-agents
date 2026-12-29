package transcript

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type agyStatusQuota struct {
	RemainingFraction *float64 `json:"remaining_fraction"`
	ResetInSeconds    *float64 `json:"reset_in_seconds"`
}

type agyUsageFile struct {
	Quota      map[string]agyStatusQuota `json:"quota"`
	ObservedAt time.Time                 `json:"observed_at"`
}

func agyUsageFilePath() string {
	dir := strings.TrimSpace(os.Getenv("HERDR_PLUGIN_STATE_DIR"))
	if dir == "" {
		if h, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(h, ".local", "state", "herdr", "plugins", "permgps.telegram-agents")
		}
	}
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "agy-usage.json")
}

// agyQuotaFromFile reads agy-usage.json (written by an agy statusline hook)
// and formats buckets as "🔑 gemini-5h: 74% (32m) | gemini-weekly: 19% (13h30m)".
func agyQuotaFromFile(now time.Time) string {
	p := agyUsageFilePath()
	if p == "" {
		return ""
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	var f agyUsageFile
	if json.Unmarshal(raw, &f) != nil || len(f.Quota) == 0 {
		return ""
	}
	if !f.ObservedAt.IsZero() && now.Sub(f.ObservedAt) > 2*time.Hour {
		return ""
	}
	keys := make([]string, 0, len(f.Quota))
	for k := range f.Quota {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		info := f.Quota[k]
		if info.RemainingFraction == nil {
			continue
		}
		usedPct := int((1.0-*info.RemainingFraction)*100 + 0.5)
		if usedPct < 0 {
			usedPct = 0
		}
		entry := fmt.Sprintf("%s: %d%%", k, usedPct)
		if info.ResetInSeconds != nil {
			entry += " (" + formatAgyDuration(int(*info.ResetInSeconds)) + ")"
		}
		parts = append(parts, entry)
	}
	if len(parts) == 0 {
		return ""
	}
	return "🔑 " + strings.Join(parts, " | ")
}

func formatAgyDuration(seconds int) string {
	if seconds < 0 {
		seconds = 0
	}
	days := seconds / 86400
	rem := seconds % 86400
	hours := rem / 3600
	mins := (rem % 3600) / 60
	if days > 0 {
		return fmt.Sprintf("%dd%dh", days, hours)
	}
	if hours > 0 {
		return fmt.Sprintf("%dh%dm", hours, mins)
	}
	if mins > 0 || seconds == 0 {
		return fmt.Sprintf("%dm", mins)
	}
	return "<1m"
}

type agyUsageLine struct {
	Type         string `json:"type"`
	CreatedAt    string `json:"created_at"`
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
}

// AgyTokenFooter returns the exact agy quota percentages from agy-usage.json
// when available, falling back to a rolling 5h / 7d token summary from recent
// Antigravity transcripts.
func AgyTokenFooter(now time.Time) string {
	if s := agyQuotaFromFile(now); s != "" {
		return s
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	brainDir := filepath.Join(home, agyHomeDir)
	entries, err := os.ReadDir(brainDir)
	if err != nil {
		return ""
	}
	cut5h := now.Add(-5 * time.Hour)
	cut7d := now.Add(-7 * 24 * time.Hour)
	var tok5h, tok7d int64

	for _, e := range entries {
		if !e.IsDir() || !agyConversationID.MatchString(e.Name()) {
			continue
		}
		p := filepath.Join(brainDir, e.Name(), agyLogsDir, "transcript.jsonl")
		info, err := os.Stat(p)
		if err != nil || !info.Mode().IsRegular() || info.ModTime().Before(cut7d) {
			continue
		}
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for sc.Scan() {
			line := sc.Bytes()
			if !bytes.Contains(line, agyMarkPlanner) {
				continue
			}
			var rec agyUsageLine
			if json.Unmarshal(line, &rec) != nil || rec.Type != "PLANNER_RESPONSE" {
				continue
			}
			ts := parseStamp(rec.CreatedAt)
			if ts.IsZero() || ts.Before(cut7d) {
				continue
			}
			tok := rec.InputTokens + rec.OutputTokens
			if tok <= 0 {
				continue
			}
			tok7d += tok
			if !ts.Before(cut5h) {
				tok5h += tok
			}
		}
		_ = f.Close()
	}
	if tok7d == 0 {
		return ""
	}
	return fmt.Sprintf("🔑 Agy 5h %s · 7d %s", formatTokenCount(tok5h), formatTokenCount(tok7d))
}

func formatTokenCount(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.0fk", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}
