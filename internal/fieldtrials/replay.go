package fieldtrials

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
)

// Stream a finite snapshot including its own coordinate system. Keep the wire
// journal on disk unchanged and use the same decoder as the live stream.
func (s *Service) replay(w http.ResponseWriter, dir string) error {
	info, _, err := s.readRun(dir)
	if err != nil {
		return err
	}
	a, err := runAdapter(dir, info)
	if err != nil {
		return err
	}
	profileData, err := os.ReadFile(filepath.Join(dir, "profile.json"))
	if err != nil {
		return err
	}
	var cfg struct {
		Nodes json.RawMessage `json:"nodes"`
		Trial struct {
			Origin   json.RawMessage `json:"origin"`
			Observer *int            `json:"observerNodeId"`
		} `json:"fieldTrial"`
	}
	if err := json.Unmarshal(profileData, &cfg); err != nil {
		return err
	}
	path, err := journalPath(dir)
	if err != nil {
		return err
	}
	nodeFile := nodeFilename.MatchString(filepath.Base(path))
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Content-Disposition", `attachment; filename="lake-`+info.ID+`.jsonl"`)
	w.Header().Set("Cache-Control", "no-store")
	enc := json.NewEncoder(w)
	if err := enc.Encode(map[string]any{"schema": "aquasim-lake-replay/v1", "name": info.Name, "created": info.Created, "finished": info.Finished, "startGPS": info.StartGPS, "origin": cfg.Trial.Origin, "observerNodeId": cfg.Trial.Observer, "nodes": cfg.Nodes}); err != nil {
		return err
	}
	reader := bufio.NewReaderSize(io.LimitReader(f, st.Size()), 256*1024)
	skipped := 0
	for {
		line, err := reader.ReadSlice('\n')
		if err == io.EOF {
			if len(line) > 0 {
				skipped++
			}
			break
		}
		if err == bufio.ErrBufferFull {
			for err == bufio.ErrBufferFull {
				_, err = reader.ReadSlice('\n')
			}
			skipped++
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		line, isFrame := observationLine(line, nodeFile)
		if !isFrame {
			continue
		}
		event, err := interpret(line, a)
		if err != nil {
			skipped++
			continue
		}
		if err := enc.Encode(event); err != nil {
			return err
		}
	}
	return enc.Encode(map[string]any{"end": true, "skipped": skipped})
}
