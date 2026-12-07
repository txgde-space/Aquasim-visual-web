// Local launch scripts are catalogued by filename. A sibling JSON holds their editable configuration.
package fieldtrials

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"aquasim-standalone/internal/field"
)

type profileFile struct{ path, script, folder string }
type document map[string]json.RawMessage

func libraryID(stem string) string { return fmt.Sprintf("file-%x", sha256.Sum256([]byte(stem))) }

func (f profileFile) read() ([]byte, error) {
	st, err := os.Lstat(f.path)
	if err == nil {
		if !st.Mode().IsRegular() {
			return nil, bad("配置必须是普通文件")
		}
		return os.ReadFile(f.path)
	}
	if !errors.Is(err, os.ErrNotExist) || f.script == "" {
		return nil, err
	}
	var doc document
	if err = json.Unmarshal(builtin, &doc); err != nil {
		return nil, err
	}
	name := strings.TrimSuffix(f.script, filepath.Ext(f.script))
	doc["fieldTrial"], err = json.Marshal(map[string]any{"name": name, "launchScript": "./" + f.script, "ns3Root": "", "adapter": "raw"})
	doc["nodes"] = json.RawMessage("[]")
	if err != nil {
		return nil, err
	}
	return json.Marshal(doc)
}

func (s *Service) sources() (map[string]profileFile, error) {
	result := map[string]profileFile{}
	old, err := os.ReadDir(filepath.Join(s.dir, "profiles"))
	if err != nil {
		return nil, err
	}
	for _, f := range old {
		stem, ok := strings.CutSuffix(f.Name(), ".json")
		if ok && validID.MatchString(stem) && f.Type().IsRegular() {
			result[stem] = profileFile{path: filepath.Join(s.dir, "profiles", f.Name())}
		}
	}
	files, err := os.ReadDir(s.library)
	if errors.Is(err, os.ErrNotExist) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	s.collectFiles(result, "", files)
	for _, f := range files {
		if !f.IsDir() || strings.HasPrefix(f.Name(), ".") {
			continue
		}
		children, err := os.ReadDir(filepath.Join(s.library, f.Name()))
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
			continue
		}
		if err != nil {
			return nil, err
		}
		s.collectFiles(result, f.Name(), children)
	}
	return result, nil
}

// Inspect just the top level of each experiment, never its ns-3 build or source tree.
func (s *Service) collectFiles(result map[string]profileFile, folder string, files []os.DirEntry) {
	dir := filepath.Join(s.library, folder)
	profiles := make(map[string]profileFile)
	configured := make(map[string]bool)
	for _, file := range files {
		if !file.Type().IsRegular() || strings.HasPrefix(file.Name(), ".") {
			continue
		}
		ext := filepath.Ext(file.Name())
		if ext != ".sh" && ext != ".json" {
			continue
		}
		stem := strings.TrimSuffix(file.Name(), ext)
		entry := profiles[stem]
		entry.folder = folder
		entry.path = filepath.Join(dir, stem+".json")
		if ext == ".sh" {
			entry.script = file.Name()
		} else if folder != "" {
			// A project can also contain compile_commands.json and tool configuration.
			st, err := file.Info()
			if err != nil || st.Size() > 2<<20 {
				continue
			}
			data, err := entry.read()
			var cfg profile
			if err != nil || json.Unmarshal(data, &cfg) != nil || cfg.Trial.Name == "" {
				continue
			}
			configured[stem] = true
		}
		profiles[stem] = entry
	}
	for stem, f := range profiles {
		if len(configured) != 0 && !configured[stem] {
			continue
		}
		result[libraryID(filepath.ToSlash(filepath.Join(folder, stem)))] = f
	}
}

func (s *Service) profileDir(profileID string) (string, error) {
	if profileID == "" {
		return s.library, nil
	}
	source, err := s.profileSource(profileID)
	if err != nil {
		return "", err
	}
	return filepath.Join(s.library, source.folder), nil
}
func (s *Service) profileSource(id string) (profileFile, error) {
	all, err := s.sources()
	if err != nil {
		return profileFile{}, err
	}
	item, ok := all[id]
	if !ok {
		return profileFile{}, os.ErrNotExist
	}
	return item, nil
}
func (s *Service) profiles(w http.ResponseWriter, r *http.Request, parts []string) error {
	s.profileMu.Lock()
	defer s.profileMu.Unlock()
	if r.Method == "GET" && len(parts) == 1 {
		all, err := s.sources()
		if err != nil {
			return err
		}
		out := []entry{}
		for key, f := range all {
			data, err := f.read()
			var p profile
			// Older installations seeded this exact sample. Keep user-edited copies visible.
			if key == "swarm-five" && bytes.Equal(data, builtin) {
				continue
			}
			if err == nil && json.Unmarshal(data, &p) == nil && p.Trial.Name != "" {
				out = append(out, entry{ID: key, Name: p.Trial.Name, Script: f.script, Folder: f.folder})
			} else if f.script != "" {
				out = append(out, entry{ID: key, Name: f.script, Script: f.script, Folder: f.folder})
			}
		}
		sort.Slice(out, func(i, j int) bool {
			if (out[i].Script == "") != (out[j].Script == "") {
				return out[i].Script != ""
			}
			if out[i].Name == out[j].Name {
				return out[i].ID < out[j].ID
			}
			return out[i].Name < out[j].Name
		})
		field.JSON(w, 200, out)
		return nil
	}
	if r.Method == "GET" && len(parts) == 2 {
		f, err := s.profileSource(parts[1])
		if err != nil {
			return err
		}
		data, err := f.read()
		if err != nil {
			return err
		}
		if !json.Valid(data) {
			return bad("试验配置 JSON 格式错误")
		}
		field.JSON(w, 200, json.RawMessage(data))
		return nil
	}
	if r.Method != "POST" || len(parts) != 1 {
		return requestError{404, "未知试验接口"}
	}
	var body struct {
		ID, Scope, CopyFrom string
		Document            document
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&body) != nil || body.Document == nil {
		return bad("配置 JSON 无效")
	}
	var file profileFile
	doc := body.Document
	if body.ID == "" {
		if body.Scope == "topology" {
			return bad("请先保存试验参数")
		}
		if body.CopyFrom != "" {
			source, err := s.profileSource(body.CopyFrom)
			if err != nil {
				return err
			}
			file.folder = source.folder
		}

	} else {
		f, err := s.profileSource(body.ID)
		if err != nil {
			return err
		}
		file = f
		if body.Scope != "" {
			data, err := file.read()
			if err != nil {
				return err
			}
			var stored document
			if json.Unmarshal(data, &stored) != nil || stored == nil {
				return bad("原试验配置无效")
			}
			switch body.Scope {
			case "parameters":
				stored["fieldTrial"] = doc["fieldTrial"]
			case "topology":
				if err := mergeTopology(stored, doc); err != nil {
					return err
				}
			default:
				return bad("未知的保存范围")
			}
			doc = stored
		}
	}
	var trial settings
	if json.Unmarshal(doc["fieldTrial"], &trial) != nil || strings.TrimSpace(trial.Name) == "" || len(trial.Name) > 400 {
		return bad("试验名称无效")
	}
	// A manual calibration needs a saved origin. Automatic coordinates can be rebuilt from the map.
	if body.Scope != "" {
		var savedOrigin struct {
			Origin *struct{ Longitude, Latitude float64 }
		}
		var editor struct {
			Nodes []struct{ GPSFix json.RawMessage }
		}
		var requested struct {
			OriginMode string
			Origin     json.RawMessage
		}
		json.Unmarshal(body.Document["fieldTrial"], &requested)
		json.Unmarshal(doc["fieldTrial"], &savedOrigin)
		json.Unmarshal(doc["editor"], &editor)
		for _, node := range editor.Nodes {
			if len(node.GPSFix) > 0 && savedOrigin.Origin == nil && requested.OriginMode != "map" && len(requested.Origin) > 0 && string(requested.Origin) != "null" {
				return bad("标定节点需要坐标原点，请先保存含原点的试验参数")
			}
		}
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	var newDir string
	if body.ID == "" {
		stem := id()
		if err := os.MkdirAll(s.library, 0755); err != nil {
			return err
		}
		if body.CopyFrom == "" {
			folder := strings.TrimSpace(trial.Name)
			if filepath.Base(folder) != folder || strings.HasPrefix(folder, ".") || strings.ContainsAny(folder, `/\:`) || len(folder) > 160 {
				folder = stem
			}
			newDir = filepath.Join(s.library, folder)
			err := os.Mkdir(newDir, 0755)
			if errors.Is(err, os.ErrExist) {
				folder += "-" + stem
				newDir = filepath.Join(s.library, folder)
				err = os.Mkdir(newDir, 0755)
			}
			if err != nil {
				return err
			}
			file.folder = folder
			stem = "experiment"
		}
		file.path = filepath.Join(s.library, file.folder, stem+".json")
		body.ID = libraryID(filepath.ToSlash(filepath.Join(file.folder, stem)))
	}
	if err := save(file.path, data); err != nil {
		if newDir != "" {
			_ = os.Remove(newDir)
		}
		return err
	}
	field.JSON(w, 200, entry{ID: body.ID, Name: trial.Name, Script: file.script, Folder: file.folder})
	return nil
}

func mergeTopology(stored, current document) error {
	var nodes []document
	if json.Unmarshal(current["nodes"], &nodes) != nil || nodes == nil {
		return bad("缺少拓扑节点")
	}
	var editor document
	if json.Unmarshal(current["editor"], &editor) != nil || editor == nil {
		return bad("缺少拓扑编辑信息")
	}
	if raw, ok := stored["editor"]; ok {
		var previous document
		if json.Unmarshal(raw, &previous) != nil || previous == nil {
			return bad("原拓扑编辑信息无效")
		}
		for _, key := range []string{"nodes", "canvas", "selectedIds"} {
			if value, ok := editor[key]; ok {
				previous[key] = value
			} else {
				delete(previous, key)
			}
		}
		editor = previous
	}
	data, err := json.Marshal(editor)
	if err != nil {
		return err
	}
	stored["nodes"] = current["nodes"]
	stored["editor"] = data
	return nil
}
