package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/permgps/herdr-telegram-agents/internal/domain"
)

const fileWatchInterval = 3 * time.Second

type watchedFile struct {
	path   string
	cancel context.CancelFunc
}

type fileWatcher struct {
	mu      sync.Mutex
	watches map[int][]watchedFile // threadID -> active watches
}

func newFileWatcher() *fileWatcher {
	return &fileWatcher{watches: map[int][]watchedFile{}}
}

// startWatch starts polling path every fileWatchInterval and sends the file
// to threadID whenever its modification time or size changes.
func (i *inbound) startWatch(ctx context.Context, threadID, replyTo int, cwd, rawPath string) error {
	rawPath = strings.TrimSpace(rawPath)
	if rawPath == "" {
		return i.reply(ctx, threadID, replyTo, "usage: /watch <file-path>")
	}
	p := rawPath
	if !filepath.IsAbs(p) && cwd != "" {
		p = filepath.Join(cwd, p)
	}
	p = filepath.Clean(p)
	if i.watcher == nil {
		i.watcher = newFileWatcher()
	}
	watchCtx, cancel := context.WithCancel(context.Background())
	i.watcher.mu.Lock()
	i.watcher.watches[threadID] = append(i.watcher.watches[threadID], watchedFile{path: p, cancel: cancel})
	i.watcher.mu.Unlock()

	var lastMod time.Time
	var lastSize int64 = -1
	if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() && info.Size() > 0 && info.Size() <= maxArtifactBytes {
		lastMod = info.ModTime()
		lastSize = info.Size()
		if data, err := os.ReadFile(p); err == nil && len(data) > 0 && len(data) <= maxArtifactBytes {
			_ = i.tg.SendDocument(ctx, domain.Document{
				ThreadID: threadID,
				Name:     filepath.Base(p),
				Data:     data,
				Caption:  filepath.Base(p),
				ReplyTo:  replyTo,
			})
		}
	}

	go func() {
		ticker := time.NewTicker(fileWatchInterval)
		defer ticker.Stop()
		for {
			select {
			case <-watchCtx.Done():
				return
			case <-ticker.C:
				info, err := os.Stat(p)
				if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > maxArtifactBytes {
					continue
				}
				if info.ModTime().Equal(lastMod) && info.Size() == lastSize {
					continue
				}
				data, err := os.ReadFile(p)
				if err != nil || len(data) == 0 || len(data) > maxArtifactBytes {
					continue
				}
				lastMod = info.ModTime()
				lastSize = info.Size()
				_ = i.tg.SendDocument(watchCtx, domain.Document{
					ThreadID: threadID,
					Name:     filepath.Base(p),
					Data:     data,
					Caption:  "updated: " + filepath.Base(p),
				})
			}
		}
	}()

	return i.reply(ctx, threadID, replyTo, fmt.Sprintf("👁 watching %s (use /unwatch to stop)", p))
}

func (i *inbound) stopWatches(ctx context.Context, threadID, replyTo int) error {
	if i.watcher == nil {
		return i.reply(ctx, threadID, replyTo, "no active file watches in this topic")
	}
	i.watcher.mu.Lock()
	list := i.watcher.watches[threadID]
	delete(i.watcher.watches, threadID)
	i.watcher.mu.Unlock()
	if len(list) == 0 {
		return i.reply(ctx, threadID, replyTo, "no active file watches in this topic")
	}
	for _, w := range list {
		w.cancel()
	}
	return i.reply(ctx, threadID, replyTo, fmt.Sprintf("stopped %d file watch(es)", len(list)))
}
