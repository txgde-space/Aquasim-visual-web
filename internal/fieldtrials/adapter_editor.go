package fieldtrials

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"aquasim-standalone/internal/field"
)

func (s *Service) editAdapter(w http.ResponseWriter, r *http.Request, id string) error {
	if r.Method != "GET" && r.Method != "PUT" && r.Method != "POST" {
		return requestError{405, "不支持的适配器操作"}
	}
	if _, builtin := findAdapter(id); builtin || !localAdapterID.MatchString(id) {
		return bad("请选择自定义适配器编号（1–80 位小写字母、数字、横线或下划线）")
	}
	profileID := r.URL.Query().Get("profile")
	if !validID.MatchString(profileID) {
		return bad("请先选择或保存试验")
	}
	src, err := s.profileSource(profileID)
	if err != nil {
		return err
	}
	base, err := os.OpenRoot(s.library)
	if err != nil {
		return err
	}
	defer base.Close()
	root := base
	if src.folder != "" {
		root, err = base.OpenRoot(src.folder)
		if err != nil {
			return err
		}
		defer root.Close()
	}
	name := id + adapterSuffix
	key := filepath.Join(root.Name(), name)
	if r.Method == "POST" {
		var draft struct{ Content, Hex string }
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&draft); err != nil {
			return bad("试解码请求无效")
		}
		frame, err := hex.DecodeString(strings.Join(strings.Fields(draft.Hex), ""))
		if err != nil || len(frame) == 0 || len(frame) > 65535 {
			return bad("请输入 1–65535 字节的十六进制样例，每字节两位")
		}
		a, err := validateAdapterDraft(id, []byte(draft.Content))
		if err != nil {
			return err
		}
		result, err := a.decode(frame)
		if err != nil {
			return bad(err.Error())
		}
		field.JSON(w, 200, result)
		return nil
	}
	if r.Method == "PUT" {
		s.projectMu.Lock()
		defer s.projectMu.Unlock()
	}
	st, err := root.Lstat(name)
	missing := errors.Is(err, os.ErrNotExist)
	if err != nil && (!missing || r.Method == "GET") {
		return err
	}
	mode := os.FileMode(0600)
	var version string
	if !missing {
		if !st.Mode().IsRegular() || st.Size() > maxAdapterSource {
			return bad("请选择 256 KiB 以内的普通适配器文件")
		}
		f, err := root.Open(name)
		if err != nil {
			return err
		}
		content, err := io.ReadAll(io.LimitReader(f, maxAdapterSource+1))
		f.Close()
		if err != nil {
			return err
		}
		if len(content) > maxAdapterSource || !utf8.Valid(content) {
			return bad("适配器须为 256 KiB 以内的 UTF-8 文件")
		}
		mode = st.Mode().Perm()
		version = fileVersion(key, content)
		if r.Method == "GET" {
			field.JSON(w, 200, map[string]string{"content": string(content), "version": version})
			return nil
		}
	}
	if (missing && r.Header.Get("If-None-Match") != "*") || (!missing && r.Header.Get("If-Match") != version) {
		return requestError{409, "磁盘文件已更改或编号已存在，请核对后再保存"}
	}
	content, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxAdapterSource))
	if err != nil {
		return bad("保存内容须在 256 KiB 以内")
	}
	if _, err := validateAdapterDraft(id, content); err != nil {
		return err
	}
	if err := publishFile(root, name, content, mode, missing); err != nil {
		if errors.Is(err, os.ErrExist) {
			return requestError{409, "适配器编号已存在"}
		}
		return err
	}
	field.JSON(w, 200, map[string]string{"version": fileVersion(key, content)})
	return nil
}

func validateAdapterDraft(id string, content []byte) (adapter, error) {
	if len(content) > maxAdapterSource || !utf8.Valid(content) || bytes.IndexByte(content, 0) >= 0 {
		return adapter{}, bad("适配器须为 256 KiB 以内的 UTF-8 JavaScript")
	}
	a, err := compileAdapter(id, content)
	if err != nil {
		return adapter{}, bad(err.Error())
	}
	return a, nil
}
