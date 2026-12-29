package app

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/permgps/herdr-telegram-agents/internal/domain"
)

type topicUsage struct {
	Label        string
	Model        string
	Turns        int
	OutputTokens int
	Duration     time.Duration
}

// usageTracker aggregates completed turn metadata per topic for /stats.
type usageTracker struct {
	mu     sync.RWMutex
	topics map[int]*topicUsage
}

func newUsageTracker() *usageTracker {
	return &usageTracker{topics: map[int]*topicUsage{}}
}

func (u *usageTracker) Record(threadID int, label string, meta domain.TurnMeta) {
	if u == nil || threadID == 0 {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	st, ok := u.topics[threadID]
	if !ok {
		st = &topicUsage{}
		u.topics[threadID] = st
	}
	if label != "" {
		st.Label = label
	}
	if meta.Model != "" {
		st.Model = meta.Model
	}
	st.Turns++
	if meta.OutputTokens > 0 {
		st.OutputTokens += meta.OutputTokens
	}
	if d, ok := meta.Duration(); ok && d > 0 {
		st.Duration += d
	}
}

func (u *usageTracker) FormatTopic(threadID int) string {
	u.mu.RLock()
	defer u.mu.RUnlock()
	st, ok := u.topics[threadID]
	if !ok || st.Turns == 0 {
		return "no completed turns recorded in this topic yet"
	}
	return formatUsageLine(st)
}

func (u *usageTracker) FormatAll() string {
	u.mu.RLock()
	defer u.mu.RUnlock()
	if len(u.topics) == 0 {
		return "no completed turns recorded yet"
	}
	ids := make([]int, 0, len(u.topics))
	for id := range u.topics {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	var b strings.Builder
	totalTurns, totalTokens := 0, 0
	var totalDur time.Duration
	for _, id := range ids {
		st := u.topics[id]
		totalTurns += st.Turns
		totalTokens += st.OutputTokens
		totalDur += st.Duration
		name := st.Label
		if name == "" {
			name = fmt.Sprintf("topic %d", id)
		}
		fmt.Fprintf(&b, "• %s: %s\n", name, formatUsageLine(st))
	}
	fmt.Fprintf(&b, "\nTotal: %d turns", totalTurns)
	if totalTokens > 0 {
		fmt.Fprintf(&b, " · %d out tokens", totalTokens)
	}
	if totalDur > 0 {
		fmt.Fprintf(&b, " · %s", totalDur.Round(time.Second))
	}
	return b.String()
}

func formatUsageLine(st *topicUsage) string {
	parts := []string{fmt.Sprintf("%d turns", st.Turns)}
	if st.OutputTokens > 0 {
		parts = append(parts, fmt.Sprintf("%d out tokens", st.OutputTokens))
	}
	if st.Duration > 0 {
		parts = append(parts, st.Duration.Round(time.Second).String())
	}
	if st.Model != "" {
		parts = append(parts, st.Model)
	}
	return strings.Join(parts, " · ")
}
