package app

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/permgps/herdr-telegram-agents/internal/domain"
)

const (
	newPickerPrefix   = "np:"
	newPickerWS       = "np:w:"
	newPickerKind     = "np:k:"
	newPickerCancel   = "np:cancel"
)

var newPickerKinds = []string{"agy", "claude", "codex", "opencode", "gemini", "pi"}

func isNewPicker(data string) bool {
	return strings.HasPrefix(data, newPickerPrefix)
}

// openNewPicker shows clickable workspace buttons for a bare /new in General.
func (i *inbound) openNewPicker(ctx context.Context, cmd domain.GeneralCommand) error {
	workspaces, err := i.herdr.ListWorkspaces(ctx)
	if err != nil {
		return i.reply(ctx, 0, cmd.MessageID, newListFailed+failureReason(err))
	}
	if len(workspaces) == 0 {
		return i.reply(ctx, 0, cmd.MessageID, newNoWorkspaces)
	}
	i.newPickerWorkspaces = append([]domain.Workspace(nil), workspaces...)
	buttons := make([]domain.Button, 0, len(workspaces)+1)
	for idx, ws := range workspaces {
		buttons = append(buttons, domain.Button{
			Text: ws.Label,
			Data: fmt.Sprintf("%s%d", newPickerWS, idx),
		})
	}
	buttons = append(buttons, domain.Button{Text: "Cancel", Data: newPickerCancel})
	return i.absorb(i.send(ctx, domain.Outgoing{
		ThreadID: 0,
		Text:     "Start a new agent — choose a workspace:",
		ReplyTo:  cmd.MessageID,
		Buttons:  buttons,
	}))
}

// PressNewPicker handles workspace and agent-kind button presses from /new.
func (i *inbound) PressNewPicker(ctx context.Context, ev domain.ButtonPressed) error {
	if ev.Data == newPickerCancel {
		_ = i.tg.AnswerButton(ctx, ev.CallbackID, "cancelled")
		return i.tg.EditText(ctx, ev.MessageID, "cancelled", false, nil)
	}
	if strings.HasPrefix(ev.Data, newPickerWS) {
		idx, err := strconv.Atoi(strings.TrimPrefix(ev.Data, newPickerWS))
		if err != nil || idx < 0 || idx >= len(i.newPickerWorkspaces) {
			_ = i.tg.AnswerButton(ctx, ev.CallbackID, "expired, run /new again")
			return nil
		}
		ws := i.newPickerWorkspaces[idx]
		_ = i.tg.AnswerButton(ctx, ev.CallbackID, ws.Label)
		var buttons []domain.Button
		for kIdx, kind := range newPickerKinds {
			buttons = append(buttons, domain.Button{
				Text: kind,
				Data: fmt.Sprintf("%s%d:%s", newPickerKind, idx, kind),
				Row:  kIdx/2 + 1,
			})
		}
		buttons = append(buttons, domain.Button{Text: "Cancel", Data: newPickerCancel, Row: len(newPickerKinds)/2 + 2})
		return i.tg.EditText(ctx, ev.MessageID, fmt.Sprintf("Workspace: %s\nChoose an agent:", ws.Label), false, buttons)
	}
	if strings.HasPrefix(ev.Data, newPickerKind) {
		rest := strings.TrimPrefix(ev.Data, newPickerKind)
		parts := strings.SplitN(rest, ":", 2)
		if len(parts) != 2 {
			_ = i.tg.AnswerButton(ctx, ev.CallbackID, "invalid choice")
			return nil
		}
		idx, err := strconv.Atoi(parts[0])
		if err != nil || idx < 0 || idx >= len(i.newPickerWorkspaces) {
			_ = i.tg.AnswerButton(ctx, ev.CallbackID, "expired, run /new again")
			return nil
		}
		ws := i.newPickerWorkspaces[idx]
		kind := parts[1]
		_ = i.tg.AnswerButton(ctx, ev.CallbackID, fmt.Sprintf("starting %s…", kind))
		_ = i.tg.EditText(ctx, ev.MessageID, fmt.Sprintf(newStartingFmt, kind, ws.Label), false, nil)
		return i.startAgent(ctx, domain.GeneralCommand{FromID: ev.FromID, MessageID: ev.MessageID}, domain.Command{
			Kind:      domain.CmdNew,
			Workspace: ws.Label,
			AgentKind: kind,
		})
	}
	_ = i.tg.AnswerButton(ctx, ev.CallbackID, "")
	return nil
}
