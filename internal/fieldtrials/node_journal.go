package fieldtrials

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
)

var nodeFilename = regexp.MustCompile(`^node\.?[1-9][0-9]{0,4}\.json$`)

// A station has one local modem. Older runs and external producers use NDJSON.
func journalPath(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var path string
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !nodeFilename.MatchString(entry.Name()) {
			continue
		}
		if path != "" {
			return "", fmt.Errorf("场次目录含多个本机节点日志")
		}
		path = filepath.Join(dir, entry.Name())
	}
	if path == "" {
		path = filepath.Join(dir, "frames.jsonl")
	}
	return path, nil
}

// The modem writes one array member per line, then seals the document on close.
// Header, position samples and footer do not represent modem frames.
func observationLine(line []byte, nodeFile bool) ([]byte, bool) {
	if !nodeFile {
		return line, true
	}
	line = bytes.TrimPrefix(bytes.TrimSpace(line), []byte(","))
	if bytes.HasPrefix(line, []byte(`{"meta":`)) || bytes.HasPrefix(line, []byte(`],`)) {
		return nil, false
	}
	var row struct {
		Position []float64 `json:"position"`
	}
	if json.Unmarshal(line, &row) == nil && len(row.Position) == 3 {
		return nil, false
	}
	return line, true
}

func completeLines(file *os.File, size int64) (int64, error) {
	buf := make([]byte, 4096)
	for size > 0 {
		n := min(size, int64(len(buf)))
		if _, err := file.ReadAt(buf[:n], size-n); err != nil {
			return 0, err
		}
		last := bytes.LastIndexByte(buf[:n], '\n')
		size -= n
		if last >= 0 {
			return size + int64(last+1), nil
		}
	}
	return 0, nil
}

func hasNodeFooter(file *os.File, size int64) bool {
	n := min(size, int64(160))
	b, err := io.ReadAll(io.NewSectionReader(file, size-n, n))
	return err == nil && bytes.Contains(b, []byte("\n],\"finished\":"))
}
