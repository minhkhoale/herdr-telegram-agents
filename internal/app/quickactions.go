package app

import (
	"context"
	"log/slog"
	"strings"

	"github.com/permgps/herdr-telegram-agents/internal/domain"
)

const (
	quickActionPrefix = "qa:"
	quickActionScreen = "qa:screen"
	quickActionDiff   = "qa:diff"
	quickActionStop   = "qa:stop"
	quickActionInt    = "qa:int"
	quickActionKey    = "qa:key:"
)

func quickDoneButtons() []domain.Button {
	return []domain.Button{
		{Text: "🖥 Screen", Data: quickActionScreen, Row: 1},
		{Text: "📊 Diff", Data: quickActionDiff, Row: 1},
	}
}

func quickBlockedButtons() []domain.Button {
	return []domain.Button{
		{Text: "✅ Yes", Data: quickActionKey + "y", Row: 1},
		{Text: "❌ No", Data: quickActionKey + "n", Row: 1},
		{Text: "⏎ Enter", Data: quickActionKey + "enter", Row: 2},
		{Text: "⏹ Esc", Data: quickActionKey + "esc", Row: 2},
	}
}

func quickWorkingButtons() []domain.Button {
	return []domain.Button{
		{Text: "⏹ Stop", Data: quickActionStop, Row: 1},
		{Text: "⛔ Ctrl-C", Data: quickActionInt, Row: 1},
	}
}

// postWorkingStatus posts a single silent "⏳ working…" message with quick
// Stop/Ctrl-C buttons when an agent starts working, if none is already up.
func (o *outbound) postWorkingStatus(ctx context.Context, key domain.Key) {
	if o.paused() || o.posts() == domain.PostsHeld {
		return
	}
	if _, already := o.workingMsg[key]; already {
		return
	}
	entry, ok := o.topics.Entry(key)
	if !ok || entry.ThreadID == 0 {
		return
	}
	id, err := o.tg.Send(ctx, domain.Outgoing{
		ThreadID: entry.ThreadID,
		Text:     "⏳ working…",
		Buttons:  quickWorkingButtons(),
	})
	if err != nil {
		o.log.Debug("working status send failed", slog.String("key", key.String()), slog.Any("err", err))
		return
	}
	o.workingMsg[key] = id
}

// clearWorkingStatus removes the temporary "⏳ working…" message for key.
func (o *outbound) clearWorkingStatus(ctx context.Context, key domain.Key) {
	id, ok := o.workingMsg[key]
	if !ok {
		return
	}
	delete(o.workingMsg, key)
	if id != 0 {
		_ = o.tg.DeleteMessage(ctx, id)
	}
}

func isQuickAction(data string) bool {
	return strings.HasPrefix(data, quickActionPrefix)
}

// PressQuickAction handles inline quick-action buttons (Screen, Diff, Stop, Ctrl-C).
func (i *inbound) PressQuickAction(ctx context.Context, ev domain.ButtonPressed) error {
	key, ok := i.topics.KeyForThread(ev.ThreadID)
	if !ok {
		_ = i.tg.AnswerButton(ctx, ev.CallbackID, "no agent in this topic")
		return nil
	}
	agent, live := i.agents(key)
	if !live {
		_ = i.tg.AnswerButton(ctx, ev.CallbackID, "agent is gone")
		return nil
	}
	msg := domain.TopicMessage{ThreadID: ev.ThreadID, MessageID: ev.MessageID, FromID: ev.FromID}
	switch ev.Data {
	case quickActionScreen:
		_ = i.tg.AnswerButton(ctx, ev.CallbackID, "fetching screen…")
		return i.out.Screen(ctx, key, 0)
	case quickActionDiff:
		_ = i.tg.AnswerButton(ctx, ev.CallbackID, "running git diff…")
		spec, _ := domain.ParseGit([]string{"diff"})
		return i.gitCommand(ctx, msg, key, agent, spec)
	case quickActionStop:
		_ = i.tg.AnswerButton(ctx, ev.CallbackID, stoppedReply)
		i.releasePicker(key, "stop")
		return i.control(ctx, msg, key, "stop", domain.KeyEscape, stoppedReply)
	case quickActionInt:
		_ = i.tg.AnswerButton(ctx, ev.CallbackID, interruptedReply)
		i.releasePicker(key, "interrupt")
		return i.control(ctx, msg, key, "interrupt", domain.KeyInterrupt, interruptedReply)
	default:
		if strings.HasPrefix(ev.Data, quickActionKey) {
			k := strings.TrimPrefix(ev.Data, quickActionKey)
			if err := i.herdr.SendKeys(ctx, key.PaneID, []string{k}); err != nil {
				_ = i.tg.AnswerButton(ctx, ev.CallbackID, "⚠️ "+failureReason(err))
				return nil
			}
			_ = i.tg.AnswerButton(ctx, ev.CallbackID, "sent "+k)
			_ = i.tg.EditButtons(ctx, ev.MessageID, []domain.Button{{Text: "✅ sent " + k, Data: doneData}})
			return nil
		}
		_ = i.tg.AnswerButton(ctx, ev.CallbackID, "")
		return nil
	}
}
