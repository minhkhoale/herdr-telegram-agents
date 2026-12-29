package app

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/permgps/herdr-telegram-agents/internal/domain"
)

const (
	shellTimeout     = 30 * time.Second
	shellInlineLimit = 3500
	shellPaneSettle  = 750 * time.Millisecond
)

func (i *inbound) isShellTopic(threadID int) bool {
	if i.shellTopics == nil {
		return false
	}
	_, ok := i.shellTopics[threadID]
	return ok
}

// openShellTopic creates a real Herdr tab/pane in the chosen workspace
// (defaulting to the first workspace) and links a dedicated 💻 shell
// Telegram topic to that pane.
func (i *inbound) openShellTopic(ctx context.Context, cmd domain.GeneralCommand, workspace string) error {
	workspaces, err := i.herdr.ListWorkspaces(ctx)
	if err != nil {
		return i.reply(ctx, 0, cmd.MessageID, newListFailed+failureReason(err))
	}
	if len(workspaces) == 0 {
		return i.reply(ctx, 0, cmd.MessageID, newNoWorkspaces)
	}
	ws := workspaces[0]
	if name := strings.TrimSpace(workspace); name != "" {
		found := false
		for _, w := range workspaces {
			if strings.EqualFold(w.Label, name) || strings.HasPrefix(strings.ToLower(w.Label), strings.ToLower(name)) {
				ws = w
				found = true
				break
			}
		}
		if !found {
			return i.reply(ctx, 0, cmd.MessageID, fmt.Sprintf(newNoMatchFmt, name))
		}
	}
	tab, err := i.herdr.CreateTab(ctx, ws.ID)
	if err != nil {
		return i.reply(ctx, 0, cmd.MessageID, newTabFailedPrefix+failureReason(err))
	}
	_ = i.herdr.RenameTab(ctx, tab.ID, "shell")
	topicName := "💻 shell"
	if ws.Label != "" {
		topicName = fmt.Sprintf("💻 shell (%s)", ws.Label)
	}
	topic, err := i.tg.CreateTopic(ctx, topicName, domain.StatusIdle)
	if err != nil {
		_ = i.herdr.ClosePane(ctx, tab.RootPaneID)
		return i.reply(ctx, 0, cmd.MessageID, "⚠️ could not create shell topic: "+failureReason(err))
	}
	if i.shellTopics == nil {
		i.shellTopics = map[int]string{}
	}
	i.shellTopics[topic.ThreadID] = tab.RootPaneID
	_ = i.send(ctx, domain.Outgoing{
		ThreadID: topic.ThreadID,
		Text:     fmt.Sprintf("💻 Linked to Herdr shell pane %s in %s.\nType any command directly, or use /screen, /interrupt, /focus, /close.", tab.RootPaneID, ws.Label),
	})
	return i.reply(ctx, 0, cmd.MessageID, fmt.Sprintf("created %s (pane %s)", topicName, tab.RootPaneID))
}

// handleShellTopic forwards commands typed in a shell topic to its linked
// Herdr pane and posts back the updated terminal screen.
func (i *inbound) handleShellTopic(ctx context.Context, msg domain.TopicMessage) error {
	paneID := i.shellTopics[msg.ThreadID]
	line := strings.TrimSpace(msg.Text)
	if line == "" {
		return nil
	}
	switch strings.ToLower(line) {
	case "/screen":
		return i.postShellScreen(ctx, msg.ThreadID, msg.MessageID, paneID)
	case "/stop":
		if err := i.herdr.SendKeys(ctx, paneID, []string{domain.KeyEscape}); err != nil {
			return i.reply(ctx, msg.ThreadID, msg.MessageID, "⚠️ "+failureReason(err))
		}
		return i.reply(ctx, msg.ThreadID, msg.MessageID, stoppedReply)
	case "/interrupt":
		if err := i.herdr.SendKeys(ctx, paneID, []string{domain.KeyInterrupt}); err != nil {
			return i.reply(ctx, msg.ThreadID, msg.MessageID, "⚠️ "+failureReason(err))
		}
		return i.reply(ctx, msg.ThreadID, msg.MessageID, interruptedReply)
	case "/focus":
		if err := i.herdr.Focus(ctx, paneID); err != nil {
			return i.reply(ctx, msg.ThreadID, msg.MessageID, "⚠️ "+failureReason(err))
		}
		return i.reply(ctx, msg.ThreadID, msg.MessageID, "focused pane "+paneID)
	case "/close":
		if err := i.herdr.ClosePane(ctx, paneID); err != nil {
			return i.reply(ctx, msg.ThreadID, msg.MessageID, "⚠️ "+failureReason(err))
		}
		delete(i.shellTopics, msg.ThreadID)
		return i.reply(ctx, msg.ThreadID, msg.MessageID, "closed shell pane "+paneID)
	}
	if err := i.herdr.SendText(ctx, paneID, line); err != nil {
		return i.reply(ctx, msg.ThreadID, msg.MessageID, "⚠️ "+failureReason(err))
	}
	if err := i.herdr.SendKeys(ctx, paneID, []string{"enter"}); err != nil {
		return i.reply(ctx, msg.ThreadID, msg.MessageID, "⚠️ "+failureReason(err))
	}
	select {
	case <-time.After(shellPaneSettle):
	case <-ctx.Done():
		return ctx.Err()
	}
	return i.postShellScreen(ctx, msg.ThreadID, msg.MessageID, paneID)
}

func (i *inbound) postShellScreen(ctx context.Context, threadID, replyTo int, paneID string) error {
	screen, err := i.herdr.ReadScreen(ctx, paneID, domain.ScreenVisible, domain.MaxScreenLines)
	if err != nil {
		return i.reply(ctx, threadID, replyTo, "⚠️ "+failureReason(err))
	}
	text := strings.TrimSpace(screen.Text)
	if text == "" {
		text = "(empty screen)"
	}
	return i.absorb(i.send(ctx, domain.Outgoing{
		ThreadID: threadID,
		Text:     text,
		Code:     true,
		MaxParts: 3,
		ReplyTo:  replyTo,
	}))
}

// runShellCommand runs a one-off /sh command via bash -c in cwd with a 30s
// timeout and posts stdout+stderr as a code block (or output.txt when long).
func (i *inbound) runShellCommand(ctx context.Context, threadID, replyTo int, cwd, cmdLine string) error {
	cmdLine = strings.TrimSpace(cmdLine)
	if cmdLine == "" {
		return i.reply(ctx, threadID, replyTo, "usage: /sh <command>")
	}
	runCtx, cancel := context.WithTimeout(ctx, shellTimeout)
	defer cancel()
	c := exec.CommandContext(runCtx, "bash", "-c", cmdLine)
	if cwd != "" {
		c.Dir = cwd
	}
	var buf bytes.Buffer
	c.Stdout = &buf
	c.Stderr = &buf
	err := c.Run()
	out := strings.TrimRight(buf.String(), "\n")
	if out == "" {
		if err != nil {
			out = err.Error()
		} else {
			out = "(ok, no output)"
		}
	} else if err != nil {
		out += "\n\n[exit: " + err.Error() + "]"
	}
	if len(out) > shellInlineLimit {
		doc := domain.Document{
			ThreadID: threadID,
			Name:     "output.txt",
			Data:     []byte(out + "\n"),
			ReplyTo:  replyTo,
		}
		if sendErr := i.tg.SendDocument(ctx, doc); sendErr == nil {
			return nil
		}
	}
	return i.absorb(i.send(ctx, domain.Outgoing{
		ThreadID: threadID,
		Text:     out,
		Code:     true,
		MaxParts: 3,
		ReplyTo:  replyTo,
	}))
}

// runPS lists the coding agent's own child/descendant processes for paneID
// (via Herdr's PaneProcesses), falling back to workspace cwd or all user
// processes in General.
func (i *inbound) runPS(ctx context.Context, threadID, replyTo int, paneID, cwd string) error {
	var script string
	if paneID != "" && i.paneProcesses != nil {
		if pids, err := i.paneProcesses(ctx, paneID); err == nil && len(pids) > 0 {
			var parts []string
			for _, p := range pids {
				parts = append(parts, fmt.Sprintf("%d", p))
			}
			pidList := strings.Join(parts, " ")
			script = fmt.Sprintf(`all="%s"; queue="$all"; while [ -n "$queue" ]; do next=""; for p in $queue; do for c in $(pgrep -P "$p" 2>/dev/null); do case " $all " in *" $c "*) ;; *) all="$all $c"; next="$next $c" ;; esac; done; done; queue="$next"; done; csv=$(echo "$all" | tr ' ' ','); out=$(ps -p "$csv" -o pid=,etime=,pcpu=,args= 2>/dev/null | grep -vE '^ *[0-9]+ +[^ ]+ +[^ ]+ +(/bin/)?(ba)?sh *$|^ *[0-9]+ +[^ ]+ +[^ ]+ +agy ' | awk '{pid=$1; et=$2; cpu=$3; $1=$2=$3=""; sub(/^ +/,""); if (length($0)>80) $0=substr($0,1,77)"..."; printf "%%-8s %%-9s %%4s%%%%  %%s\n", pid, et, cpu, $0}'); [ -n "$out" ] && echo "$out" || echo "(no background scripts running in this agent pane)"`, pidList)
		}
	}
	if script == "" && cwd != "" {
		quoted := "'" + strings.ReplaceAll(cwd, "'", "'\\''") + "'"
		script = fmt.Sprintf(`CWD=%s; found=0; for p in /proc/[0-9]*; do pid=${p#/proc/}; [ -O "$p" ] || continue; d=$(readlink "$p/cwd" 2>/dev/null) || continue; case "$d" in "$CWD"|"$CWD"/*) cmd=$(ps -p "$pid" -o pid=,etime=,pcpu=,args= 2>/dev/null); [ -z "$cmd" ] && continue; echo "$cmd" | grep -qE 'bash -c|readlink|ps -p|^ *[0-9]+ +[^ ]+ +[^ ]+ +(/bin/)?(ba)?sh *$|^ *[0-9]+ +[^ ]+ +[^ ]+ +agy ' && continue; echo "$cmd" | awk '{pid=$1; et=$2; cpu=$3; $1=$2=$3=""; sub(/^ +/,""); if (length($0)>80) $0=substr($0,1,77)"..."; printf "%%-8s %%-9s %%4s%%%%  %%s\n", pid, et, cpu, $0}'; found=1 ;; esac; done; [ "$found" -eq 0 ] && echo "(no background scripts running in $CWD)"`, quoted)
	} else if script == "" {
		script = `ps -u "$USER" -o pid=,etime=,pcpu=,args= --sort=-%cpu | grep -vE 'ps -u|sshd|systemd|\(sd-pam\)|dbus-daemon|^ *[0-9]+ +[^ ]+ +[^ ]+ +(/bin/)?(ba)?sh *$' | head -n 15 | awk '{pid=$1; et=$2; cpu=$3; $1=$2=$3=""; sub(/^ +/,""); if (length($0)>80) $0=substr($0,1,77)"..."; printf "%-8s %-9s %4s%%  %s\n", pid, et, cpu, $0}'`
	}
	script += `; if command -v nvidia-smi >/dev/null 2>&1; then gpu=$(nvidia-smi --query-gpu=index,name,utilization.gpu,memory.used,memory.total --format=csv,noheader 2>/dev/null | grep -v "No devices" || true); [ -n "$gpu" ] && printf "\n--- GPUs ---\n%s\n" "$gpu"; fi; true`
	return i.runShellCommand(ctx, threadID, replyTo, "", script)
}
