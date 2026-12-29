package compose

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/permgps/herdr-telegram-agents/internal/adapters/transcript"
)

// TapAgyUsage reads agy statusLine JSON from in, writes {"quota", "observed_at"}
// atomically to outPath, and either copies raw stdin to out (when printLine is
// false, for piping into a user's own statusLine command) or writes the
// formatted quota line (when printLine is true).
func TapAgyUsage(in io.Reader, out io.Writer, outPath string, printLine bool) error {
	raw, err := io.ReadAll(in)
	if !printLine && len(raw) > 0 {
		_, _ = out.Write(raw)
	}
	if err != nil {
		return err
	}
	var payload struct {
		Quota json.RawMessage `json:"quota"`
	}
	if json.Unmarshal(raw, &payload) == nil && len(payload.Quota) > 2 {
		record, mErr := json.Marshal(struct {
			Quota      json.RawMessage `json:"quota"`
			ObservedAt time.Time       `json:"observed_at"`
		}{
			Quota:      payload.Quota,
			ObservedAt: time.Now().UTC(),
		})
		if mErr == nil {
			_ = os.MkdirAll(filepath.Dir(outPath), 0o700)
			tmp := outPath + ".tmp"
			if wErr := os.WriteFile(tmp, record, 0o600); wErr == nil {
				_ = os.Rename(tmp, outPath)
			}
		}
	}
	if printLine {
		if line := transcript.AgyTokenFooter(time.Now()); line != "" {
			_, _ = io.WriteString(out, line+"\n")
		}
	}
	return nil
}
