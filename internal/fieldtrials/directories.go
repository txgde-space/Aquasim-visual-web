package fieldtrials

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"

	"aquasim-standalone/internal/field"
)

func (s *Service) directories(w http.ResponseWriter, r *http.Request) error {
	if r.Method != http.MethodGet {
		return requestError{405, "目录选择仅支持浏览"}
	}
	name := r.URL.Query().Get("path")
	profileID := r.URL.Query().Get("profile")
	if name == "" && profileID == "" && len(s.projects) > 0 {
		name = s.projects[0]
	}
	if !filepath.IsAbs(name) {
		base, err := s.profileDir(profileID)
		if err != nil {
			return err
		}
		name = filepath.Join(base, name)
	}
	dir, err := filepath.Abs(name)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	// A fresh installation may not have an experiments directory yet.
	for r.URL.Query().Get("path") == "" && errors.Is(err, os.ErrNotExist) && dir != filepath.Dir(dir) {
		dir = filepath.Dir(dir)
		entries, err = os.ReadDir(dir)
	}
	if err != nil {
		return bad("无法浏览服务器目录：" + err.Error())
	}
	type entry struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}
	children := []entry{}
	for _, item := range entries {
		path := filepath.Join(dir, item.Name())
		if !item.IsDir() {
			if item.Type()&os.ModeSymlink == 0 {
				continue
			}
			if info, err := os.Stat(path); err != nil || !info.IsDir() {
				continue
			}
		}
		children = append(children, entry{item.Name(), path})
	}
	w.Header().Set("Cache-Control", "no-store")
	field.JSON(w, 200, map[string]any{"path": dir, "parent": filepath.Dir(dir), "children": children})
	return nil
}
