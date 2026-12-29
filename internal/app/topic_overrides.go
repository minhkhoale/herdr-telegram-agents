package app

import (
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/permgps/herdr-telegram-agents/internal/domain"
)

// topicOverride holds optional per-topic overrides for outbound settings.
// Nil fields inherit the global option.
type topicOverride struct {
	Done   *domain.DoneMode
	Fold   *int
	Silent *bool
	Meta   *bool
}

func (ov topicOverride) empty() bool {
	return ov.Done == nil && ov.Fold == nil && ov.Silent == nil && ov.Meta == nil
}

// topicOverrides stores per-topic option overrides in memory, keyed by threadID.
type topicOverrides struct {
	mu   sync.RWMutex
	byID map[int]topicOverride
}

func newTopicOverrides() *topicOverrides {
	return &topicOverrides{byID: map[int]topicOverride{}}
}

func (t *topicOverrides) Get(threadID int) topicOverride {
	if t == nil || threadID == 0 {
		return topicOverride{}
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.byID[threadID]
}

func (t *topicOverrides) Reset(threadID int) {
	if t == nil || threadID == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.byID, threadID)
}

// Apply parses and applies "/topic <key> <value>" for threadID.
func (t *topicOverrides) Apply(threadID int, args []string) (string, error) {
	if len(args) == 0 {
		return t.Format(threadID), nil
	}
	if strings.EqualFold(args[0], "reset") {
		t.Reset(threadID)
		return "topic overrides cleared (using global defaults)", nil
	}
	if len(args) < 2 {
		return "", fmt.Errorf("usage: /topic [done|fold|silent|meta <value|default> | reset]")
	}
	key := strings.ToLower(args[0])
	val := strings.ToLower(args[1])
	clearVal := val == "default" || val == "reset"

	t.mu.Lock()
	defer t.mu.Unlock()
	ov := t.byID[threadID]
	switch key {
	case "done":
		if clearVal {
			ov.Done = nil
		} else {
			m := domain.DoneMode(val)
			if m != domain.DoneFormatted && m != domain.DoneReply && m != domain.DoneScreen {
				return "", fmt.Errorf("done must be formatted, reply, screen, or default")
			}
			ov.Done = &m
		}
	case "fold":
		if clearVal {
			ov.Fold = nil
		} else {
			n, err := strconv.Atoi(val)
			if err != nil || n < 0 {
				return "", fmt.Errorf("fold must be a non-negative number or default")
			}
			ov.Fold = &n
		}
	case "silent":
		if clearVal {
			ov.Silent = nil
		} else {
			b, err := parseOnOff(val)
			if err != nil {
				return "", fmt.Errorf("silent must be on, off, or default")
			}
			ov.Silent = &b
		}
	case "meta":
		if clearVal {
			ov.Meta = nil
		} else {
			b, err := parseOnOff(val)
			if err != nil {
				return "", fmt.Errorf("meta must be on, off, or default")
			}
			ov.Meta = &b
		}
	default:
		return "", fmt.Errorf("unknown topic setting %q (use done, fold, silent, meta, or reset)", key)
	}
	if ov.empty() {
		delete(t.byID, threadID)
	} else {
		t.byID[threadID] = ov
	}
	return t.formatLocked(threadID), nil
}

func (t *topicOverrides) Format(threadID int) string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.formatLocked(threadID)
}

func (t *topicOverrides) formatLocked(threadID int) string {
	ov, ok := t.byID[threadID]
	if !ok || ov.empty() {
		return "topic overrides: none (using global defaults)\nset with: /topic done|fold|silent|meta <value|default>"
	}
	var parts []string
	if ov.Done != nil {
		parts = append(parts, "done="+string(*ov.Done))
	}
	if ov.Fold != nil {
		parts = append(parts, fmt.Sprintf("fold=%d", *ov.Fold))
	}
	if ov.Silent != nil {
		parts = append(parts, fmt.Sprintf("silent=%v", *ov.Silent))
	}
	if ov.Meta != nil {
		parts = append(parts, fmt.Sprintf("meta=%v", *ov.Meta))
	}
	return "topic overrides: " + strings.Join(parts, ", ")
}

func parseOnOff(s string) (bool, error) {
	switch s {
	case "on", "true", "yes", "1":
		return true, nil
	case "off", "false", "no", "0":
		return false, nil
	default:
		return false, fmt.Errorf("invalid bool %q", s)
	}
}
