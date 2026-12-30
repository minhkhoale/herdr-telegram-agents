package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/permgps/herdr-telegram-agents/internal/domain"
)

const (
	fbPrefix = "fb:"
	fbUp     = "fb:up"
	fbEntry  = "fb:e:"
	fbMax    = 30
)

type fileBrowserState struct {
	dir     string
	entries []string // sorted names (dirs end with "/")
}

func isFileBrowser(data string) bool {
	return strings.HasPrefix(data, fbPrefix)
}

func (i *inbound) isFilesTopic(threadID int) bool {
	if i.filesTopics == nil {
		return false
	}
	_, ok := i.filesTopics[threadID]
	return ok
}

type persistedUtilityTopics struct {
	FilesThreadID int    `json:"files_thread_id"`
	FilesDir      string `json:"files_dir"`
	ShellThreadID int    `json:"shell_thread_id"`
	ShellPaneID   string `json:"shell_pane_id"`
}

func utilityTopicsPath() string {
	dir := strings.TrimSpace(os.Getenv("HERDR_PLUGIN_STATE_DIR"))
	if dir == "" {
		if h, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(h, ".local", "state", "herdr", "plugins", "permgps.telegram-agents")
		}
	}
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "utility_topics.json")
}

func loadUtilityTopics() persistedUtilityTopics {
	p := utilityTopicsPath()
	if p == "" {
		return persistedUtilityTopics{}
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return persistedUtilityTopics{}
	}
	var st persistedUtilityTopics
	_ = json.Unmarshal(raw, &st)
	return st
}

func saveUtilityTopics(st persistedUtilityTopics) {
	p := utilityTopicsPath()
	if p == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	if data, err := json.MarshalIndent(st, "", "  "); err == nil {
		_ = os.WriteFile(p, append(data, '\n'), 0o600)
	}
}

// ensureUtilityTopics loads or creates the default 📁 files and 💻 shell
// topics once, persisting their thread IDs so daemon restarts reuse the
// same Telegram topics instead of creating duplicates.
func (i *inbound) ensureUtilityTopics(ctx context.Context) {
	saved := loadUtilityTopics()
	changed := false

	if len(i.filesTopics) == 0 {
		dir := saved.FilesDir
		if dir == "" {
			if h, err := os.UserHomeDir(); err == nil {
				dir = h
			} else {
				dir = "."
			}
		}
		if i.filesTopics == nil {
			i.filesTopics = map[int]*fileBrowserState{}
		}
		if saved.FilesThreadID != 0 {
			i.filesTopics[saved.FilesThreadID] = &fileBrowserState{dir: dir}
		} else if topic, err := i.tg.CreateTopic(ctx, "📁 files", domain.StatusIdle); err == nil {
			st := &fileBrowserState{dir: dir}
			i.filesTopics[topic.ThreadID] = st
			saved.FilesThreadID = topic.ThreadID
			saved.FilesDir = dir
			changed = true
			text, buttons := st.render()
			_ = i.send(ctx, domain.Outgoing{
				ThreadID: topic.ThreadID,
				Text:     text,
				Buttons:  buttons,
			})
		}
	}

	if len(i.shellTopics) == 0 {
		if i.shellTopics == nil {
			i.shellTopics = map[int]string{}
		}
		if saved.ShellThreadID != 0 {
			paneID := saved.ShellPaneID
			if paneID == "" {
				if workspaces, err := i.herdr.ListWorkspaces(ctx); err == nil && len(workspaces) > 0 {
					if tab, err := i.herdr.CreateTab(ctx, workspaces[0].ID); err == nil {
						_ = i.herdr.RenameTab(ctx, tab.ID, "shell")
						paneID = tab.RootPaneID
						saved.ShellPaneID = paneID
						changed = true
					}
				}
			}
			if paneID != "" {
				i.shellTopics[saved.ShellThreadID] = paneID
			}
		} else if workspaces, err := i.herdr.ListWorkspaces(ctx); err == nil && len(workspaces) > 0 {
			ws := workspaces[0]
			if tab, err := i.herdr.CreateTab(ctx, ws.ID); err == nil {
				_ = i.herdr.RenameTab(ctx, tab.ID, "shell")
				if topic, err := i.tg.CreateTopic(ctx, "💻 shell", domain.StatusIdle); err == nil {
					i.shellTopics[topic.ThreadID] = tab.RootPaneID
					saved.ShellThreadID = topic.ThreadID
					saved.ShellPaneID = tab.RootPaneID
					changed = true
					_ = i.send(ctx, domain.Outgoing{
						ThreadID: topic.ThreadID,
						Text:     fmt.Sprintf("💻 Linked to Herdr shell pane %s in %s.\nType any command directly, or use /screen, /interrupt, /focus, /close.", tab.RootPaneID, ws.Label),
					})
				} else {
					_ = i.herdr.ClosePane(ctx, tab.RootPaneID)
				}
			}
		}
	}

	if changed {
		saveUtilityTopics(saved)
	}
}

// openFilesTopic creates a dedicated "📁 files" forum topic rooted at dir
// (defaulting to the user's home dir) and posts the initial file browser.
func (i *inbound) openFilesTopic(ctx context.Context, cmd domain.GeneralCommand, dir string) error {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		if h, err := os.UserHomeDir(); err == nil {
			dir = h
		} else {
			dir = "."
		}
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	topic, err := i.tg.CreateTopic(ctx, "📁 files", domain.StatusIdle)
	if err != nil {
		return i.reply(ctx, 0, cmd.MessageID, "⚠️ could not create files topic: "+failureReason(err))
	}
	if i.filesTopics == nil {
		i.filesTopics = map[int]*fileBrowserState{}
	}
	st := &fileBrowserState{dir: dir}
	i.filesTopics[topic.ThreadID] = st
	text, buttons := st.render()
	_ = i.send(ctx, domain.Outgoing{
		ThreadID: topic.ThreadID,
		Text:     text,
		Buttons:  buttons,
	})
	return i.reply(ctx, 0, cmd.MessageID, fmt.Sprintf("created 📁 files topic (%s)", dir))
}

// handleFilesTopic lets the operator type a path directly in the 📁 files
// topic to jump to a directory or download a file.
func (i *inbound) handleFilesTopic(ctx context.Context, msg domain.TopicMessage) error {
	st := i.filesTopics[msg.ThreadID]
	raw := strings.TrimSpace(msg.Text)
	if raw == "" {
		return nil
	}
	p := raw
	if !filepath.IsAbs(p) {
		p = filepath.Join(st.dir, p)
	}
	p = filepath.Clean(p)
	info, err := os.Stat(p)
	if err != nil {
		return i.reply(ctx, msg.ThreadID, msg.MessageID, fmt.Sprintf("⚠️ not found: %s", p))
	}
	if info.IsDir() {
		st.dir = p
		text, buttons := st.render()
		return i.absorb(i.send(ctx, domain.Outgoing{
			ThreadID: msg.ThreadID,
			Text:     text,
			ReplyTo:  msg.MessageID,
			Buttons:  buttons,
		}))
	}
	return i.uploadFile(ctx, msg.ThreadID, msg.MessageID, p)
}

// PressFileBrowser handles folder navigation and file download button presses.
func (i *inbound) PressFileBrowser(ctx context.Context, ev domain.ButtonPressed) error {
	st, ok := i.filesTopics[ev.ThreadID]
	if !ok {
		_ = i.tg.AnswerButton(ctx, ev.CallbackID, "expired, run /files again")
		return nil
	}
	if ev.Data == fbUp {
		parent := filepath.Dir(st.dir)
		st.dir = parent
		_ = i.tg.AnswerButton(ctx, ev.CallbackID, parent)
		text, buttons := st.render()
		return i.tg.EditText(ctx, ev.MessageID, text, false, buttons)
	}
	if strings.HasPrefix(ev.Data, fbEntry) {
		idx, err := strconv.Atoi(strings.TrimPrefix(ev.Data, fbEntry))
		if err != nil || idx < 0 || idx >= len(st.entries) {
			_ = i.tg.AnswerButton(ctx, ev.CallbackID, "stale list")
			return nil
		}
		name := st.entries[idx]
		full := filepath.Join(st.dir, strings.TrimSuffix(name, "/"))
		if strings.HasSuffix(name, "/") {
			st.dir = full
			_ = i.tg.AnswerButton(ctx, ev.CallbackID, name)
			text, buttons := st.render()
			return i.tg.EditText(ctx, ev.MessageID, text, false, buttons)
		}
		_ = i.tg.AnswerButton(ctx, ev.CallbackID, "uploading "+name+"…")
		return i.uploadFile(ctx, ev.ThreadID, ev.MessageID, full)
	}
	_ = i.tg.AnswerButton(ctx, ev.CallbackID, "")
	return nil
}

func (i *inbound) uploadFile(ctx context.Context, threadID, replyTo int, p string) error {
	info, err := os.Stat(p)
	if err != nil || !info.Mode().IsRegular() {
		return i.reply(ctx, threadID, replyTo, "⚠️ cannot read file: "+filepath.Base(p))
	}
	if info.Size() == 0 {
		return i.reply(ctx, threadID, replyTo, "⚠️ file is empty: "+filepath.Base(p))
	}
	if info.Size() > maxArtifactBytes {
		return i.reply(ctx, threadID, replyTo, fmt.Sprintf("⚠️ %s is too large (%d MB, max 10 MB)", filepath.Base(p), info.Size()/(1<<20)))
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return i.reply(ctx, threadID, replyTo, "⚠️ read failed: "+err.Error())
	}
	if err := i.tg.SendDocument(ctx, domain.Document{
		ThreadID: threadID,
		Name:     filepath.Base(p),
		Data:     data,
		Caption:  p,
		ReplyTo:  replyTo,
	}); err != nil {
		return i.reply(ctx, threadID, replyTo, "⚠️ upload failed: "+failureReason(err))
	}
	return nil
}

func (st *fileBrowserState) render() (string, []domain.Button) {
	entries, err := os.ReadDir(st.dir)
	if err != nil {
		return fmt.Sprintf("📁 %s\n⚠️ %v", st.dir, err), []domain.Button{{Text: "⬆️ ..", Data: fbUp, Row: 1}}
	}
	var dirs, files []string
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		isDir := e.IsDir()
		if !isDir && e.Type()&os.ModeSymlink != 0 {
			if info, err := os.Stat(filepath.Join(st.dir, name)); err == nil && info.IsDir() {
				isDir = true
			}
		}
		if isDir {
			dirs = append(dirs, name+"/")
		} else {
			files = append(files, name)
		}
	}
	sort.Strings(dirs)
	sort.Strings(files)
	all := append(dirs, files...)
	truncated := len(all) > fbMax
	if truncated {
		all = all[:fbMax]
	}
	st.entries = all
	buttons := []domain.Button{{Text: "⬆️ ..", Data: fbUp, Row: 1}}
	for idx, name := range all {
		icon := "📄 "
		if strings.HasSuffix(name, "/") {
			icon = "📁 "
		}
		buttons = append(buttons, domain.Button{
			Text: icon + name,
			Data: fmt.Sprintf("%s%d", fbEntry, idx),
			Row:  idx/2 + 2,
		})
	}
	header := "📁 " + st.dir
	if len(all) == 0 {
		header += "\n(empty)"
	} else if truncated {
		header += fmt.Sprintf("\n(showing first %d items; type a path to jump)", fbMax)
	}
	return header, buttons
}
