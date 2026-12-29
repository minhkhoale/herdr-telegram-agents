package transcript

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

type agyUsageLine struct {
	Type         string `json:"type"`
	CreatedAt    string `json:"created_at"`
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
}

// AgyTokenFooter scans recent Antigravity transcripts (modified within 7 days)
// and returns a compact rolling 5h / 7d token summary (e.g.
// "🔑 Agy 5h 142k · 7d 1.8M tokens"), or "" when no recent usage is found.
func AgyTokenFooter(now time.Time) string {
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
