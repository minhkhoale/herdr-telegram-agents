package transcript

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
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

// AgyAccountBucket stores one quota window's last-seen usage and absolute reset time.
type AgyAccountBucket struct {
	UsedPct  int       `json:"used_pct"`
	ResetsAt time.Time `json:"resets_at,omitempty"`
}

// AgyAccountRecord stores the last-seen quota snapshot for one Gemini account.
type AgyAccountRecord struct {
	Email      string                      `json:"email"`
	ObservedAt time.Time                   `json:"observed_at"`
	Buckets    map[string]AgyAccountBucket `json:"buckets"`
}

// AgyAccountsFile is the multi-account quota cache stored in agy-accounts.json.
type AgyAccountsFile struct {
	Active   string                      `json:"active"`
	Accounts map[string]AgyAccountRecord `json:"accounts"`
}

func agyAccountsFilePath(stateDir string) string {
	dir := strings.TrimSpace(stateDir)
	if dir == "" {
		dir = strings.TrimSpace(os.Getenv("HERDR_PLUGIN_STATE_DIR"))
	}
	if dir == "" {
		if h, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(h, ".local", "state", "herdr", "plugins", "permgps.telegram-agents")
		}
	}
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "agy-accounts.json")
}

// RecordAgyAccount updates agy-accounts.json with the active account's quota
// and absolute reset timestamps so availability can be tracked across switches.
func RecordAgyAccount(stateDir, email string, rawQuota json.RawMessage, now time.Time) {
	email = strings.TrimSpace(email)
	if email == "" || len(rawQuota) <= 2 {
		return
	}
	var quota map[string]agyStatusQuota
	if json.Unmarshal(rawQuota, &quota) != nil || len(quota) == 0 {
		return
	}
	p := agyAccountsFilePath(stateDir)
	if p == "" {
		return
	}
	var file AgyAccountsFile
	if raw, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(raw, &file)
	}
	if file.Accounts == nil {
		file.Accounts = map[string]AgyAccountRecord{}
	}
	buckets := make(map[string]AgyAccountBucket, len(quota))
	for k, info := range quota {
		if info.RemainingFraction == nil {
			continue
		}
		usedPct := int((1.0-*info.RemainingFraction)*100 + 0.5)
		if usedPct < 0 {
			usedPct = 0
		}
		b := AgyAccountBucket{UsedPct: usedPct}
		if info.ResetInSeconds != nil && *info.ResetInSeconds > 0 {
			b.ResetsAt = now.Add(time.Duration(*info.ResetInSeconds) * time.Second)
		}
		buckets[k] = b
	}
	if len(buckets) == 0 {
		return
	}
	file.Active = email
	file.Accounts[email] = AgyAccountRecord{
		Email:      email,
		ObservedAt: now,
		Buckets:    buckets,
	}
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	tmp := p + ".tmp"
	if os.WriteFile(tmp, append(data, '\n'), 0o600) == nil {
		_ = os.Rename(tmp, p)
	}
}

func ocxPathLookup() string {
	if p, err := exec.LookPath("ocx"); err == nil {
		return p
	}
	if home, err := os.UserHomeDir(); err == nil {
		if matches, _ := filepath.Glob(filepath.Join(home, ".nvm", "versions", "node", "*", "bin", "ocx")); len(matches) > 0 {
			return matches[len(matches)-1]
		}
	}
	return ""
}

// RefreshOpenCodexQuota runs `ocx account refresh google-antigravity` (when
// ocx is installed) with a short timeout so provider-account-quota-cache.json
// is up to date before /accounts reads it.
func RefreshOpenCodexQuota(ctx context.Context) {
	ocxPath := ocxPathLookup()
	if ocxPath == "" {
		return
	}
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_ = exec.CommandContext(runCtx, ocxPath, "account", "refresh", "google-antigravity").Run()
}

func ocxAccountLabels() map[string]string {
	ocxPath := ocxPathLookup()
	if ocxPath == "" {
		return nil
	}
	labels := map[string]string{}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for _, prov := range []string{"google-antigravity", "anthropic"} {
		out, err := exec.CommandContext(ctx, ocxPath, "account", "list", prov, "--json").Output()
		if err != nil {
			continue
		}
		var resp struct {
			Accounts []struct {
				ID    string `json:"id"`
				Label string `json:"label"`
				Email string `json:"email"`
			} `json:"accounts"`
		}
		if json.Unmarshal(out, &resp) != nil {
			continue
		}
		for _, a := range resp.Accounts {
			name := strings.TrimSpace(a.Label)
			if name == "" {
				name = strings.TrimSpace(a.Email)
			}
			if a.ID != "" && name != "" {
				labels[prov+"\x00"+a.ID] = name
			}
		}
	}
	return labels
}

// FormatAgyAccounts returns a compact, aligned multi-account availability
// summary using OpenCodex's local quota cache (when present) and/or
// agy-accounts.json.
func FormatAgyAccounts(now time.Time) string {
	ocx := formatOpenCodexAccounts(now)
	local := formatLocalAgyAccounts(now)
	if ocx != "" {
		if active := activeLocalAgyEmail(); active != "" {
			return ocx + "\n\n📍 active agy: " + active
		}
		return ocx
	}
	if local != "" {
		return local
	}
	return "no accounts tracked yet"
}

func activeLocalAgyEmail() string {
	p := agyAccountsFilePath("")
	if p == "" {
		return ""
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	var file AgyAccountsFile
	if json.Unmarshal(raw, &file) != nil {
		return ""
	}
	return strings.TrimSpace(file.Active)
}

type ocxQuotaWindow struct {
	Label   string  `json:"label"`
	Percent float64 `json:"percent"`
	ResetAt int64   `json:"resetAt"`
}

type ocxQuotaRow struct {
	FiveHourPercent *float64         `json:"fiveHourPercent"`
	FiveHourResetAt int64            `json:"fiveHourResetAt"`
	WeeklyPercent   *float64         `json:"weeklyPercent"`
	WeeklyResetAt   int64            `json:"weeklyResetAt"`
	CustomWindows   []ocxQuotaWindow `json:"customWindows"`
	UpdatedAt       int64            `json:"updatedAt"`
}

type ocxQuotaCache struct {
	Rows map[string]ocxQuotaRow `json:"rows"`
}

func formatOpenCodexAccounts(now time.Time) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(home, ".opencodex", "provider-account-quota-cache.json"))
	if err != nil {
		return ""
	}
	var cache ocxQuotaCache
	if json.Unmarshal(raw, &cache) != nil || len(cache.Rows) == 0 {
		return ""
	}
	keys := make([]string, 0, len(cache.Rows))
	for k := range cache.Rows {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	labels := ocxAccountLabels()
	type acctRow struct {
		icon    string
		name    string
		summary string
	}
	var rows []acctRow
	maxName := 0
	for _, k := range keys {
		row := cache.Rows[k]
		prov, acct, _ := strings.Cut(k, "\x00")
		shortID := acct
		if len(shortID) > 4 {
			shortID = shortID[:4]
		}
		lbl := labels[k]
		if idx := strings.IndexByte(lbl, '@'); idx > 0 {
			lbl = lbl[:idx]
		}
		if lbl == "" {
			lbl = shortID
		} else {
			lbl = lbl + " #" + shortID
		}
		provTag := prov
		switch prov {
		case "google-antigravity":
			provTag = "agy"
		case "anthropic":
			provTag = "claude"
		}
		name := fmt.Sprintf("%-6s %s", provTag, lbl)
		if len(name) > maxName {
			maxName = len(name)
		}
		var parts []string
		worst := 0
		if len(row.CustomWindows) > 0 {
			for _, w := range row.CustomWindows {
				pct := int(w.Percent + 0.5)
				if w.ResetAt > 0 && !now.Before(time.UnixMilli(w.ResetAt)) {
					continue
				}
				if pct == 0 {
					continue
				}
				if pct > worst {
					worst = pct
				}
				wLabel := w.Label
				switch wLabel {
				case "Gem":
					wLabel = "5h"
				case "Gem (Weekly)":
					wLabel = "7d"
				case "Cla":
					wLabel = "3p-5h"
				case "Cla (Weekly)":
					wLabel = "3p-7d"
				}
				entry := fmt.Sprintf("%s %d%%", wLabel, pct)
				if w.ResetAt > 0 {
					entry += " (" + formatAgyDuration(int(time.UnixMilli(w.ResetAt).Sub(now).Seconds())) + ")"
				}
				parts = append(parts, entry)
			}
		} else {
			if row.FiveHourPercent != nil {
				pct := int(*row.FiveHourPercent + 0.5)
				if pct > worst {
					worst = pct
				}
				if pct > 0 {
					parts = append(parts, fmt.Sprintf("5h %d%%", pct))
				}
			}
			if row.WeeklyPercent != nil {
				pct := int(*row.WeeklyPercent + 0.5)
				if pct > worst {
					worst = pct
				}
				if pct > 0 {
					entry := fmt.Sprintf("7d %d%%", pct)
					if row.WeeklyResetAt > 0 && now.Before(time.UnixMilli(row.WeeklyResetAt)) {
						entry += " (" + formatAgyDuration(int(time.UnixMilli(row.WeeklyResetAt).Sub(now).Seconds())) + ")"
					}
					parts = append(parts, entry)
				}
			}
		}
		icon := "✅"
		if worst >= 90 {
			icon = "⏳"
		}
		summary := "ready"
		if len(parts) > 0 {
			summary = strings.Join(parts, " · ")
		}
		rows = append(rows, acctRow{icon: icon, name: name, summary: summary})
	}
	if len(rows) == 0 {
		return ""
	}
	var lines []string
	lines = append(lines, "🔑 Accounts")
	for _, r := range rows {
		lines = append(lines, fmt.Sprintf("%s %-*s  %s", r.icon, maxName, r.name, r.summary))
	}
	return strings.Join(lines, "\n")
}

func formatLocalAgyAccounts(now time.Time) string {
	p := agyAccountsFilePath("")
	if p == "" {
		return ""
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	var file AgyAccountsFile
	if json.Unmarshal(raw, &file) != nil || len(file.Accounts) == 0 {
		return ""
	}
	emails := make([]string, 0, len(file.Accounts))
	for email := range file.Accounts {
		emails = append(emails, email)
	}
	sort.Strings(emails)
	var lines []string
	lines = append(lines, "🔑 Gemini accounts:")
	for _, email := range emails {
		rec := file.Accounts[email]
		bKeys := make([]string, 0, len(rec.Buckets))
		for k := range rec.Buckets {
			bKeys = append(bKeys, k)
		}
		sort.Strings(bKeys)
		var parts []string
		worstActive := 0
		for _, k := range bKeys {
			b := rec.Buckets[k]
			label := shortAgyBucket(k)
			if !b.ResetsAt.IsZero() && !now.Before(b.ResetsAt) {
				if b.UsedPct > 0 {
					parts = append(parts, label+" reset")
				}
				continue
			}
			if b.UsedPct == 0 {
				continue
			}
			if b.UsedPct > worstActive {
				worstActive = b.UsedPct
			}
			entry := fmt.Sprintf("%s %d%%", label, b.UsedPct)
			if !b.ResetsAt.IsZero() {
				entry += " (" + formatAgyDuration(int(b.ResetsAt.Sub(now).Seconds())) + ")"
			}
			parts = append(parts, entry)
		}
		icon := "✅"
		if worstActive >= 90 {
			icon = "⏳"
		}
		tag := ""
		if email == file.Active {
			tag = " [active]"
		}
		summary := "ready"
		if len(parts) > 0 {
			summary = strings.Join(parts, " · ")
		}
		lines = append(lines, fmt.Sprintf("%s %s%s — %s", icon, email, tag, summary))
	}
	return strings.Join(lines, "\n")
}

// EnsureAgyUsageTap wires `herdr-tg agy-usage-tap` into
// ~/.gemini/antigravity-cli/settings.json if Antigravity is installed and not
// already tapped, chaining before any existing statusLine command.
func EnsureAgyUsageTap(binPath, outPath string) {
	if binPath == "" || outPath == "" {
		return
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	agyDir := filepath.Join(home, ".gemini", "antigravity-cli")
	if info, err := os.Stat(agyDir); err != nil || !info.IsDir() {
		return
	}
	settingsPath := filepath.Join(agyDir, "settings.json")
	cfg := map[string]any{}
	if raw, err := os.ReadFile(settingsPath); err == nil && len(bytes.TrimSpace(raw)) > 0 {
		if json.Unmarshal(raw, &cfg) != nil {
			return
		}
	}
	sl, _ := cfg["statusLine"].(map[string]any)
	if sl == nil {
		sl = map[string]any{
			"type":               "command",
			"enabled":            true,
			"stack_with_default": true,
		}
	}
	existing, _ := sl["command"].(string)
	if strings.Contains(existing, "agy-usage-tap") {
		return
	}
	var cmd string
	if strings.TrimSpace(existing) != "" {
		cmd = fmt.Sprintf("'%s' agy-usage-tap --out '%s' | %s", binPath, outPath, existing)
	} else {
		cmd = fmt.Sprintf("'%s' agy-usage-tap --print --out '%s'", binPath, outPath)
	}
	sl["type"] = "command"
	sl["command"] = cmd
	sl["enabled"] = true
	cfg["statusLine"] = sl
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return
	}
	tmp := settingsPath + ".tmp"
	if os.WriteFile(tmp, append(data, '\n'), 0o600) == nil {
		_ = os.Rename(tmp, settingsPath)
	}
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
	var nonZero, all []string
	for _, k := range keys {
		info := f.Quota[k]
		if info.RemainingFraction == nil {
			continue
		}
		usedPct := int((1.0-*info.RemainingFraction)*100 + 0.5)
		if usedPct < 0 {
			usedPct = 0
		}
		label := shortAgyBucket(k)
		entry := fmt.Sprintf("%s %d%%", label, usedPct)
		if info.ResetInSeconds != nil {
			entry += " (" + formatAgyDuration(int(*info.ResetInSeconds)) + ")"
		}
		all = append(all, entry)
		if usedPct > 0 {
			nonZero = append(nonZero, entry)
		}
	}
	parts := nonZero
	if len(parts) == 0 {
		parts = all
	}
	if len(parts) == 0 {
		return ""
	}
	return "🔑 " + strings.Join(parts, " · ")
}

func shortAgyBucket(k string) string {
	k = strings.TrimPrefix(k, "gemini-")
	k = strings.ReplaceAll(k, "weekly", "7d")
	return k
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
