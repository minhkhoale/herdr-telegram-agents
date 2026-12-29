package app

import (
	"context"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/permgps/herdr-telegram-agents/internal/domain"
)

const (
	maxArtifactsPerReply = 3
	maxArtifactBytes     = 10 << 20 // 10 MiB
)

var artifactFileLinkRe = regexp.MustCompile(`\[[^\]\n]+\]\((file://[^)\s]+)\)`)

var artifactExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".webp": true, ".gif": true,
	".pdf": true, ".csv": true, ".md": true, ".json": true, ".txt": true,
}

// extractArtifactPaths returns up to maxArtifactsPerReply unique local file
// paths referenced via file:// links in text whose extension is in artifactExts.
func extractArtifactPaths(text string) []string {
	matches := artifactFileLinkRe.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(matches))
	var paths []string
	for _, m := range matches {
		u, err := url.Parse(m[1])
		if err != nil || u.Scheme != "file" || u.Path == "" {
			continue
		}
		p := filepath.Clean(u.Path)
		if !filepath.IsAbs(p) || seen[p] {
			continue
		}
		ext := strings.ToLower(filepath.Ext(p))
		if !artifactExts[ext] {
			continue
		}
		seen[p] = true
		paths = append(paths, p)
		if len(paths) >= maxArtifactsPerReply {
			break
		}
	}
	return paths
}

// sendReplyArtifacts attaches referenced local artifact files (plots, PDFs,
// reports) as silent documents replying to the posted message.
func (o *outbound) sendReplyArtifacts(ctx context.Context, threadID, replyTo int, text string) {
	for _, p := range extractArtifactPaths(text) {
		info, err := os.Stat(p)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > maxArtifactBytes {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil || len(data) == 0 || len(data) > maxArtifactBytes {
			continue
		}
		doc := domain.Document{
			ThreadID: threadID,
			Name:     filepath.Base(p),
			Data:     data,
			ReplyTo:  replyTo,
		}
		if err := o.tg.SendDocument(ctx, doc); err != nil {
			o.log.Debug("artifact send failed", slog.Int("thread_id", threadID), slog.String("name", doc.Name), slog.Any("err", err))
		}
	}
}
