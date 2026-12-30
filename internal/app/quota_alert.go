package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/permgps/herdr-telegram-agents/internal/domain"
)

const quotaAlertCooldown = 10 * time.Minute

var quotaErrorPhrases = []string{
	"quota exceeded",
	"out of quota",
	"usage limit",
	"rate limit",
	"rate_limit",
	"resource_exhausted",
	"too many requests",
	"limit reached",
	"hit your limit",
	"quota exhausted",
}

func looksLikeQuotaError(text string) bool {
	low := strings.ToLower(text)
	for _, phrase := range quotaErrorPhrases {
		if strings.Contains(low, phrase) {
			return true
		}
	}
	return false
}

// checkQuotaAlert inspects a posted reply/screen for quota or rate-limit
// errors and pings General with a one-tap Switch button (throttled per kind).
// Long formatted replies are skipped so normal prose mentioning rate limits
// does not false-positive.
func (o *outbound) checkQuotaAlert(ctx context.Context, agent domain.Agent, formatted bool, text string) {
	if formatted && len(text) > 250 {
		return
	}
	if !looksLikeQuotaError(text) {
		return
	}
	kind := strings.ToLower(strings.TrimSpace(agent.Kind))
	if kind == "" {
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
	_, _ = o.tg.Send(ctx, domain.Outgoing{
		ThreadID: 0,
		Text:     fmt.Sprintf("⚠️ %s (%s) looks like it hit a quota/rate limit.", agent.Label(), kind),
		Notify:   true,
		Buttons: []domain.Button{
			{Text: fmt.Sprintf("🔄 Switch %s account", kind), Data: switchPick + kind, Row: 1},
		},
	})
}
