package app

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/permgps/herdr-telegram-agents/internal/domain"
)

const (
	switchPrefix  = "sw:"
	switchPick    = "sw:pick:"
	switchResume  = "sw:resume"
	switchEnter   = "sw:enter"
	switchRefresh = "sw:refresh"
)

var switchKinds = []string{"agy", "claude", "codex"}

func isSwitchAction(data string) bool {
	return strings.HasPrefix(data, switchPrefix)
}

// openSwitchPicker shows clickable agent-kind buttons for bare /switch in General.
func (i *inbound) openSwitchPicker(ctx context.Context, cmd domain.GeneralCommand) error {
	var buttons []domain.Button
	for idx, kind := range switchKinds {
		buttons = append(buttons, domain.Button{
			Text: kind,
			Data: switchPick + kind,
			Row:  idx/3 + 1,
		})
	}
	return i.absorb(i.send(ctx, domain.Outgoing{
		ThreadID: 0,
		Text:     "Switch account — choose agent type:",
		ReplyTo:  cmd.MessageID,
		Buttons:  buttons,
	}))
}

// startSwitch runs /logout -> /login on one idle pane of kind (the anchor)
// and posts its login screen in General with a button to resume all other
// panes of that kind once sign-in is complete.
func (i *inbound) startSwitch(ctx context.Context, replyTo int, kind string) error {
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind == "" {
		kind = "agy"
	}
	var anchor *domain.Agent
	for _, a := range i.live() {
		if strings.EqualFold(a.Kind, kind) && a.Status != domain.StatusWorking && a.Status != domain.StatusBlocked {
			cp := a
			anchor = &cp
			break
		}
	}
	if anchor == nil {
		return i.reply(ctx, 0, replyTo, fmt.Sprintf("no idle %s agent available to switch account", kind))
	}
	i.switchAnchor = anchor.Key.PaneID
	i.switchKind = kind
	i.switchAnchorSession = ""
	if i.agentSession != nil {
		if tup, err := i.agentSession(ctx, anchor.Key.PaneID); err == nil {
			i.switchAnchorSession = tup.Value
		}
	}
	if _, err := i.herdr.Prompt(ctx, anchor.Key.PaneID, "/logout"); err != nil {
		return i.reply(ctx, 0, replyTo, "⚠️ /logout failed: "+failureReason(err))
	}
	select {
	case <-time.After(1500 * time.Millisecond):
	case <-ctx.Done():
		return ctx.Err()
	}
	if _, err := i.herdr.Prompt(ctx, anchor.Key.PaneID, "/login"); err != nil {
		return i.reply(ctx, 0, replyTo, "⚠️ /login failed: "+failureReason(err))
	}
	select {
	case <-time.After(2 * time.Second):
	case <-ctx.Done():
		return ctx.Err()
	}
	screenText := fmt.Sprintf("Sent /logout → /login to %s (%s). Complete sign-in, then tap Resume below.", anchor.Label(), anchor.Key.PaneID)
	if sc, err := i.herdr.ReadScreen(ctx, anchor.Key.PaneID, domain.ScreenVisible, domain.MaxScreenLines); err == nil && strings.TrimSpace(sc.Text) != "" {
		screenText = strings.TrimSpace(sc.Text)
		// Auto-select "1. Continue with Google" when agy shows the login method menu.
		if strings.Contains(screenText, "Select login method") || strings.Contains(screenText, "Continue with Google") {
			_ = i.herdr.SendKeys(ctx, anchor.Key.PaneID, []string{"enter"})
			select {
			case <-time.After(2 * time.Second):
			case <-ctx.Done():
				return ctx.Err()
			}
			if sc2, err := i.herdr.ReadScreen(ctx, anchor.Key.PaneID, domain.ScreenVisible, domain.MaxScreenLines); err == nil && strings.TrimSpace(sc2.Text) != "" {
				screenText = strings.TrimSpace(sc2.Text)
			}
		}
	}
	return i.absorb(i.send(ctx, domain.Outgoing{
		ThreadID: 0,
		Text:     screenText,
		Code:     true,
		MaxParts: 2,
		ReplyTo:  replyTo,
		Footer:   fmt.Sprintf("anchor: %s (%s) — sign in in that topic, then tap Resume", anchor.Label(), anchor.Key.PaneID),
		Buttons: []domain.Button{
			{Text: "⏎ Enter", Data: switchEnter, Row: 1},
			{Text: "🔄 Refresh", Data: switchRefresh, Row: 1},
			{Text: fmt.Sprintf("🔄 Resume all %s agents", kind), Data: switchResume, Row: 2},
		},
	}))
}

func (i *inbound) resumeCommandFor(ctx context.Context, paneID, kind, sessionID string) string {
	extraFlags := i.agentFlags(ctx, paneID, kind)
	var parts []string
	switch strings.ToLower(kind) {
	case "agy":
		parts = append(parts, "agy")
		hasSkip := false
		for _, f := range extraFlags {
			if f == "--dangerously-skip-permissions" {
				hasSkip = true
				break
			}
		}
		if !hasSkip {
			parts = append(parts, "--dangerously-skip-permissions")
		}
		parts = append(parts, extraFlags...)
		if sessionID != "" {
			parts = append(parts, "--conversation", sessionID)
		}
	case "claude":
		parts = append(parts, "claude")
		parts = append(parts, extraFlags...)
		if sessionID != "" {
			parts = append(parts, "--resume", sessionID)
		} else {
			parts = append(parts, "--continue")
		}
	case "codex":
		parts = append(parts, "codex")
		parts = append(parts, extraFlags...)
		if sessionID != "" {
			parts = append(parts, "resume", sessionID)
		}
	default:
		parts = append(parts, kind)
		parts = append(parts, extraFlags...)
	}
	return strings.Join(parts, " ")
}

// agentFlags reads /proc/<pid>/cmdline for the running agent process in paneID
// and returns its existing CLI flags (such as --dangerously-skip-permissions),
// stripping any previous --conversation / --resume flag so the fresh session ID
// can be appended cleanly.
func (i *inbound) agentFlags(ctx context.Context, paneID, kind string) []string {
	if i.paneProcesses == nil || paneID == "" {
		return nil
	}
	pids, err := i.paneProcesses(ctx, paneID)
	if err != nil {
		return nil
	}
	for _, pid := range pids {
		raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
		if err != nil || len(raw) == 0 {
			continue
		}
		args := bytes.Split(bytes.TrimRight(raw, "\x00"), []byte{0})
		if len(args) == 0 {
			continue
		}
		base := strings.ToLower(filepath.Base(string(args[0])))
		if base != strings.ToLower(kind) {
			continue
		}
		var flags []string
		for idx := 1; idx < len(args); idx++ {
			a := string(args[idx])
			if a == "--conversation" || a == "--resume" {
				idx++ // skip old value
				continue
			}
			if a == "--continue" || a == "resume" {
				continue
			}
			if strings.HasPrefix(a, "--conversation=") || strings.HasPrefix(a, "--resume=") {
				continue
			}
			flags = append(flags, shellQuoteArg(a))
		}
		return flags
	}
	return nil
}

func shellQuoteArg(s string) string {
	if s == "" || strings.ContainsAny(s, " \t\n'\"\\$`") {
		return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
	}
	return s
}

var (
	switchExitPollInterval = 250 * time.Millisecond
	switchExitTimeout      = 4 * time.Second
	switchForceExitTimeout = 6 * time.Second
	switchShellSettleDelay = 300 * time.Millisecond
	switchFallbackDelay    = 1500 * time.Millisecond
)

func isAgentProcess(args [][]byte, kind string) bool {
	if len(args) == 0 {
		return false
	}
	want := strings.ToLower(kind)
	if strings.ToLower(filepath.Base(string(args[0]))) == want {
		return true
	}
	if len(args) > 1 && strings.ToLower(filepath.Base(string(args[1]))) == want {
		return true
	}
	return false
}

// agentRunning reports whether a process matching kind is still running in paneID.
// The second return value is false if the pane's process list could not be queried.
func (i *inbound) agentRunning(ctx context.Context, paneID, kind string) (running bool, known bool) {
	if i.paneProcesses == nil || paneID == "" {
		return false, false
	}
	pids, err := i.paneProcesses(ctx, paneID)
	if err != nil {
		return false, false
	}
	for _, pid := range pids {
		raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
		if err != nil || len(raw) == 0 {
			continue
		}
		args := bytes.Split(bytes.TrimRight(raw, "\x00"), []byte{0})
		if isAgentProcess(args, kind) {
			return true, true
		}
	}
	return false, true
}

// waitForAgentExit waits up to timeout until the agent process in paneID has
// exited back to the shell so the relaunch command is typed into the shell
// rather than the agent's chat input. Returns (false, nil) if the agent is
// still running when timeout expires.
func (i *inbound) waitForAgentExit(ctx context.Context, paneID, kind string, timeout time.Duration) (bool, error) {
	if i.paneProcesses == nil || paneID == "" {
		select {
		case <-time.After(switchFallbackDelay):
			return true, nil
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}

	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(switchExitPollInterval)
	defer ticker.Stop()

	for {
		running, known := i.agentRunning(ctx, paneID, kind)
		if known && !running {
			select {
			case <-time.After(switchShellSettleDelay):
				return true, nil
			case <-ctx.Done():
				return false, ctx.Err()
			}
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-deadline.C:
			return false, nil
		case <-ticker.C:
		}
	}
}

// restartAgentPane exits the running agent in paneID (sending /exit, with a
// Ctrl-C fallback if it does not exit promptly) and relaunches it with its
// existing CLI flags and conversation/session ID. If sessionOverride is
// non-empty, it is used instead of querying agentSession.
func (i *inbound) restartAgentPane(ctx context.Context, paneID, kind, sessionOverride string) error {
	sessionID := sessionOverride
	if sessionID == "" && i.agentSession != nil {
		if tup, err := i.agentSession(ctx, paneID); err == nil {
			sessionID = tup.Value
		}
	}
	launch := i.resumeCommandFor(ctx, paneID, kind, sessionID)
	if _, err := i.herdr.Prompt(ctx, paneID, "/exit"); err != nil {
		return err
	}
	exited, err := i.waitForAgentExit(ctx, paneID, kind, switchExitTimeout)
	if err != nil {
		return err
	}
	if !exited {
		// Fallback: send Ctrl-C twice to force-exit the agent before giving up.
		_ = i.herdr.SendKeys(ctx, paneID, []string{"ctrl+c"})
		select {
		case <-time.After(300 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
		_ = i.herdr.SendKeys(ctx, paneID, []string{"ctrl+c"})
		exited, err = i.waitForAgentExit(ctx, paneID, kind, switchForceExitTimeout)
		if err != nil {
			return err
		}
		if !exited {
			return fmt.Errorf("agent did not exit in time")
		}
	}
	if err := i.herdr.SendText(ctx, paneID, launch); err != nil {
		return err
	}
	return i.herdr.SendKeys(ctx, paneID, []string{"enter"})
}

// restartTopicAgent handles /restart inside an agent topic.
func (i *inbound) restartTopicAgent(ctx context.Context, msg domain.TopicMessage, key domain.Key, agent domain.Agent) error {
	kind := strings.ToLower(strings.TrimSpace(agent.Kind))
	if kind == "" {
		return i.reply(ctx, msg.ThreadID, msg.MessageID, "⚠️ cannot determine agent kind to restart")
	}
	if err := i.restartAgentPane(ctx, key.PaneID, kind, ""); err != nil {
		if ctx.Err() != nil {
			return err
		}
		return i.reply(ctx, msg.ThreadID, msg.MessageID, "⚠️ restart failed: "+failureReason(err))
	}
	return i.reply(ctx, msg.ThreadID, msg.MessageID, fmt.Sprintf("🔄 restarted %s", agent.Label()))
}

// resumeOtherAgents exits and relaunches every idle pane of switchKind
// (including the anchor pane, using its pre-logout session ID) so all panes
// pick up the new credentials and resume their previous conversations.
func (i *inbound) resumeOtherAgents(ctx context.Context, replyTo int) error {
	kind := i.switchKind
	if kind == "" {
		kind = "agy"
	}
	resumed, busy, failed := 0, 0, 0
	for _, a := range i.live() {
		if !strings.EqualFold(a.Kind, kind) {
			continue
		}
		if a.Status == domain.StatusWorking || a.Status == domain.StatusBlocked {
			busy++
			continue
		}
		sessionOverride := ""
		if a.Key.PaneID == i.switchAnchor {
			sessionOverride = i.switchAnchorSession
		}
		if err := i.restartAgentPane(ctx, a.Key.PaneID, kind, sessionOverride); err != nil {
			if ctx.Err() != nil {
				return err
			}
			failed++
			continue
		}
		resumed++
	}
	summary := fmt.Sprintf("🔄 resumed %d %s agent(s)", resumed, kind)
	if busy > 0 {
		summary += fmt.Sprintf(" (%d busy, skipped)", busy)
	}
	if failed > 0 {
		summary += fmt.Sprintf(" (%d failed)", failed)
	}
	return i.reply(ctx, 0, replyTo, summary)
}

// sendSwitchCode types an OAuth auth code into the active /switch anchor pane
// from General so the operator never has to switch topics.
func (i *inbound) sendSwitchCode(ctx context.Context, cmd domain.GeneralCommand, code string) error {
	code = strings.TrimSpace(code)
	if code == "" {
		return i.reply(ctx, 0, cmd.MessageID, "usage: /code <auth-code>")
	}
	if i.switchAnchor == "" {
		return i.reply(ctx, 0, cmd.MessageID, "no active /switch session; run /switch first")
	}
	if err := i.herdr.SendText(ctx, i.switchAnchor, code); err != nil {
		return i.reply(ctx, 0, cmd.MessageID, "⚠️ "+failureReason(err))
	}
	if err := i.herdr.SendKeys(ctx, i.switchAnchor, []string{"enter"}); err != nil {
		return i.reply(ctx, 0, cmd.MessageID, "⚠️ "+failureReason(err))
	}
	select {
	case <-time.After(2 * time.Second):
	case <-ctx.Done():
		return ctx.Err()
	}
	kind := i.switchKind
	if kind == "" {
		kind = "agy"
	}
	text := "Sent auth code to " + i.switchAnchor
	if sc, err := i.herdr.ReadScreen(ctx, i.switchAnchor, domain.ScreenVisible, domain.MaxScreenLines); err == nil && strings.TrimSpace(sc.Text) != "" {
		text = strings.TrimSpace(sc.Text)
	}
	return i.absorb(i.send(ctx, domain.Outgoing{
		ThreadID: 0,
		Text:     text,
		Code:     true,
		MaxParts: 2,
		ReplyTo:  cmd.MessageID,
		Buttons: []domain.Button{
			{Text: "🔄 Refresh", Data: switchRefresh, Row: 1},
			{Text: fmt.Sprintf("🔄 Resume all %s agents", kind), Data: switchResume, Row: 2},
		},
	}))
}

// PressSwitch handles agent-kind picker and Resume button presses for /switch.
func (i *inbound) PressSwitch(ctx context.Context, ev domain.ButtonPressed) error {
	if strings.HasPrefix(ev.Data, switchPick) {
		kind := strings.TrimPrefix(ev.Data, switchPick)
		_ = i.tg.AnswerButton(ctx, ev.CallbackID, "switching "+kind+"…")
		_ = i.tg.EditText(ctx, ev.MessageID, fmt.Sprintf("Switching %s account…", kind), false, nil)
		return i.startSwitch(ctx, ev.MessageID, kind)
	}
	if ev.Data == switchEnter || ev.Data == switchRefresh {
		if i.switchAnchor == "" {
			_ = i.tg.AnswerButton(ctx, ev.CallbackID, "no active switch")
			return nil
		}
		if ev.Data == switchEnter {
			_ = i.herdr.SendKeys(ctx, i.switchAnchor, []string{"enter"})
			_ = i.tg.AnswerButton(ctx, ev.CallbackID, "sent enter")
			select {
			case <-time.After(1500 * time.Millisecond):
			case <-ctx.Done():
				return ctx.Err()
			}
		} else {
			_ = i.tg.AnswerButton(ctx, ev.CallbackID, "refreshing…")
		}
		if sc, err := i.herdr.ReadScreen(ctx, i.switchAnchor, domain.ScreenVisible, domain.MaxScreenLines); err == nil && strings.TrimSpace(sc.Text) != "" {
			kind := i.switchKind
			if kind == "" {
				kind = "agy"
			}
			buttons := []domain.Button{
				{Text: "⏎ Enter", Data: switchEnter, Row: 1},
				{Text: "🔄 Refresh", Data: switchRefresh, Row: 1},
				{Text: fmt.Sprintf("🔄 Resume all %s agents", kind), Data: switchResume, Row: 2},
			}
			return i.tg.EditText(ctx, ev.MessageID, "<pre>"+strings.TrimSpace(sc.Text)+"</pre>", true, buttons)
		}
		return nil
	}
	if ev.Data == switchResume {
		_ = i.tg.AnswerButton(ctx, ev.CallbackID, "resuming other agents…")
		_ = i.tg.EditButtons(ctx, ev.MessageID, []domain.Button{{Text: "✅ Resuming…", Data: doneData}})
		return i.resumeOtherAgents(ctx, ev.MessageID)
	}
	_ = i.tg.AnswerButton(ctx, ev.CallbackID, "")
	return nil
}
