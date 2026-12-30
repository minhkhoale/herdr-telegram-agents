package app

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/permgps/herdr-telegram-agents/internal/adapters/transcript"
	"github.com/permgps/herdr-telegram-agents/internal/domain"
)

const (
	quotaAlertCooldown  = 10 * time.Minute
	quotaAlertThreshold = 90
)

var quotaPctRe = regexp.MustCompile(`(\d{1,3})%`)

// maxQuotaPercent extracts the highest percentage (0-100) from a quota
// summary line like "🔑 5h 92% (15m) · 7d 20% (13h23m)".
func maxQuotaPercent(summary string) int {
	maxPct := 0
	for _, m := range quotaPctRe.FindAllStringSubmatch(summary, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil && n > maxPct {
			maxPct = n
		}
	}
	return maxPct
}

// checkQuotaAlert pings General with a one-tap Switch button whenever the
// agent's reported quota usage reaches or exceeds quotaAlertThreshold (90%),
// throttled to once per quotaAlertCooldown per agent kind.
func (o *outbound) checkQuotaAlert(ctx context.Context, agent domain.Agent) {
	if o.quota == nil {
		return
	}
	kind := strings.ToLower(strings.TrimSpace(agent.Kind))
	if kind == "" {
		return
	}
	summary := o.quota.PlainFooter(ctx, kind)
	if summary == "" {
		return
	}
	pct := maxQuotaPercent(summary)
	if pct < quotaAlertThreshold {
		return
	}
	if o.lastQuotaAlert == nil {
		o.lastQuotaAlert = map[string]time.Time{}
	}
	now := o.clock.Now()
	if prev, ok := o.lastQuotaAlert[kind]; ok && now.Sub(prev) < quotaAlertCooldown {
		return
	}
	o.lastQuotaAlert[kind] = now
	alertText := fmt.Sprintf("⚠️ %s quota is at %d%% (%s)", kind, pct, summary)
	if kind == "agy" {
		if accs := transcript.FormatAgyAccounts(now); accs != "" {
			alertText += "\n\n" + accs
		}
	}
	_, _ = o.tg.Send(ctx, domain.Outgoing{
		ThreadID: 0,
		Text:     alertText,
		Notify:   true,
		Buttons: []domain.Button{
			{Text: fmt.Sprintf("🔄 Switch %s account", kind), Data: switchPick + kind, Row: 1},
		},
	})
}
