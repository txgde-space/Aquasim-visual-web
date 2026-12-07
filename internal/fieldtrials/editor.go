package fieldtrials

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"aquasim-standalone/internal/field"
)

const editorFileLimit = 1 << 20

func (s *Service) editorDirectory(profileID string, draftRoot *string) (string, error) {
	var p profile
	base := s.library
	if profileID != "" {
		if !validID.MatchString(profileID) {
			return "", bad("试验编号无效")
		}
		src, err := s.profileSource(profileID)
		if err != nil {
			return "", err
		}
		base = filepath.Join(s.library, src.folder)
		if draftRoot == nil {
			data, err := src.read()
			if err != nil {
				return "", err
			}
			if err = json.Unmarshal(data, &p); err != nil {
				return "", err
			}
		}
	} else if draftRoot == nil && len(s.projects) == 1 {
		return s.projects[0], nil
	} else if draftRoot == nil {
		return "", bad("请在试验配置中填写 ns-3 运行根目录")
	}
	if draftRoot != nil {
		p.Trial.NS3Root = draftRoot
	}
	dir, err := p.Trial.resolveRoot(base)
	if err != nil {
		return "", err
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	if len(s.projects) == 0 {
		return dir, nil
	}
	for _, root := range s.projects {
		if dir == root {
			return root, nil
		}
	}
	return "", bad("该 ns-3 运行根目录未开放源码编辑，请检查服务器的 -field-project 设置")
}

// Without an operator-supplied project list, limit browsing and editing to
// ns-3 source trees. Inspect the same confined directory used for file I/O.
func isNS3SourceTree(root *os.Root) bool {
	regular := func(name string) bool {
		info, err := root.Stat(name)
		return err == nil && info.Mode().IsRegular()
	}
	return regular("src/core/model/simulator.h") && (regular("CMakeLists.txt") || regular("wscript"))
}

func editableFile(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".cc", ".cpp", ".cxx", ".c", ".h", ".hpp", ".hh", ".hxx", ".inc", ".ipp", ".tpp", ".sh", ".conf", ".cfg", ".ini", ".json", ".yaml", ".yml", ".txt", ".log":
		return true
	}
	return false
}

func (s *Service) projectFiles(w http.ResponseWriter, r *http.Request) error {
	if r.Method != "GET" && r.Method != "PUT" {
		return requestError{405, "不支持的文件操作"}
	}
	q := r.URL.Query()
	var draftRoot *string
	if q.Has("root") {
		value := q.Get("root")
		draftRoot = &value
	}
	dir, err := s.editorDirectory(q.Get("profile"), draftRoot)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if len(s.projects) == 0 && !isNS3SourceTree(root) {
		return bad("未识别为 ns-3 源码工程：" + dir + "。请选择包含 src/core/model/simulator.h 和顶层构建文件的根目录。")
	}
	name := r.URL.Query().Get("path")
	if name == "" {
		name = "."
	}
	if !fs.ValidPath(name) || strings.ContainsAny(name, "\\:") {
		return bad("工程相对路径无效")
	}
	if name != "." {
		for _, part := range strings.Split(name, "/") {
			if strings.HasPrefix(part, ".") {
				return bad("隐藏文件不属于可编辑文件")
			}
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == "PUT" {
		s.projectMu.Lock()
		defer s.projectMu.Unlock()
	}
	stat, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if stat.IsDir() && r.Method == "GET" {
		items, err := fs.ReadDir(root.FS(), name)
		if err != nil {
			return err
		}
		type entry struct {
			Name      string `json:"name"`
			Directory bool   `json:"directory"`
		}
		list := []entry{}
		for _, item := range items {
			if strings.HasPrefix(item.Name(), ".") {
				continue
			}
			if item.IsDir() || item.Type().IsRegular() && editableFile(item.Name()) {
				list = append(list, entry{item.Name(), item.IsDir()})
			}
		}
		sort.SliceStable(list, func(i, j int) bool { return list[i].Directory && !list[j].Directory })
		field.JSON(w, 200, map[string]any{"root": dir, "entries": list})
		return nil
	}
	if !stat.Mode().IsRegular() || !editableFile(name) {
		return bad("请选择工程中的源码或文本配置文件")
	}
	f, err := root.Open(name)
	if err != nil {
		return err
	}
	content, err := io.ReadAll(io.LimitReader(f, editorFileLimit+1))
	f.Close()
	if err != nil {
		return err
	}
	if len(content) > editorFileLimit || !utf8.Valid(content) || bytes.IndexByte(content, 0) >= 0 {
		return bad("编辑器支持 1 MiB 以内的 UTF-8 文本文件")
	}
	fileKey := filepath.Join(dir, name)
	if r.Method == "GET" {
		field.JSON(w, 200, map[string]string{"content": string(content), "version": fileVersion(fileKey, content)})
		return nil
	}
	if r.Header.Get("If-Match") != fileVersion(fileKey, content) {
		return requestError{409, "磁盘文件已更改，请保留草稿并重新打开文件核对"}
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, editorFileLimit))
	if err != nil || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return bad("保存内容必须是 1 MiB 以内的 UTF-8 文本")
	}
	if err := publishFile(root, name, data, stat.Mode().Perm(), false); err != nil {
		return err
	}
	field.JSON(w, 200, map[string]string{"version": fileVersion(fileKey, data)})
	return nil
}

func fileVersion(key string, data []byte) string {
	return fmt.Sprintf("%x-%x", sha256.Sum256([]byte(key)), sha256.Sum256(data))
}

func publishFile(root *os.Root, name string, data []byte, mode os.FileMode, create bool) error {
	tmp := path.Join(path.Dir(name), ".aquasim-"+id())
	out, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	_, err = out.Write(data)
	if err == nil {
		err = out.Chmod(mode)
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if create {
		return root.Link(tmp, name)
	}
	return root.Rename(tmp, name)
}
