package kernel

// Test-only archive reader verifies disk flush/retention without replaying
// historical records into the production session.
import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

func (p *logPersistence) loadRecent() ([]persistentLog, error) {
	files, err := p.files()
	if err != nil {
		return nil, err
	}
	var rows []persistentLog
	cutoff := time.Now().Add(-time.Duration(p.retention.Load()) * 24 * time.Hour)
	for _, f := range files {
		if f.size > logFileLimit {
			continue
		}
		file, err := os.Open(filepath.Join(p.dir, f.name))
		if err != nil {
			return nil, err
		}
		reader := bufio.NewReaderSize(file, 8192)
		discardLongLine := false
		for {
			line, readErr := reader.ReadSlice('\n')
			if readErr == bufio.ErrBufferFull {
				discardLongLine = true
				continue
			}
			if readErr != nil {
				break
			} // Includes an incomplete crash tail.
			if discardLongLine {
				discardLongLine = false
				continue
			}
			var r persistentLog
			if json.Unmarshal(line, &r) != nil || r.At.IsZero() || r.At.Before(cutoff) || r.At.After(time.Now().Add(time.Minute)) {
				continue
			}
			// Older versions logged every ordinary launch. Ignore only that
			// obsolete marker before applying the history bound; leave the
			// original files and meaningful operation/error records intact.
			if r.Text == "Rain 已就绪；未连接" {
				continue
			}
			r.Text = sanitizePersistentLog(r.Text, p.secrets.Load())
			rows = append(rows, r)
			if len(rows) > maxLogRecords {
				copy(rows, rows[len(rows)-maxLogRecords:])
				rows = rows[:maxLogRecords]
			}
		}
		if err := file.Close(); err != nil {
			return nil, err
		}
	}
	return rows, nil
}
