package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// A packaged binary uses its own directory. go run builds a temporary executable.
func fieldMapDirectory() string {
	exe, err := os.Executable()
	if err != nil {
		return "map"
	}
	dir := filepath.Dir(exe)
	if filepath.Base(dir) == "exe" && strings.HasPrefix(filepath.Base(filepath.Dir(filepath.Dir(dir))), "go-build") {
		return "map"
	}
	return filepath.Join(dir, "map")
}

func defaultFieldMap(dir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "HEAD" && r.Method != "GET" {
			w.Header().Set("Allow", "HEAD, GET")
			w.WriteHeader(405)
			return
		}
		f, err := os.Open(filepath.Join(dir, "default.mbtiles"))
		if errors.Is(err, os.ErrNotExist) {
			f, err = os.Open(filepath.Join(dir, "default"))
		}
		if errors.Is(err, os.ErrNotExist) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, "默认底图不可读", 500)
			return
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
			http.Error(w, "默认底图不是有效文件", 422)
			return
		}
		size := st.Size()
		tag := fmt.Sprintf(`"%x-%x"`, size, st.ModTime().UnixNano())
		h := w.Header()
		h.Set("ETag", tag)
		h.Set("Cache-Control", "no-store")
		h.Set("Accept-Ranges", "bytes")
		h.Set("Content-Type", "application/octet-stream")
		if r.Method == "HEAD" {
			h.Set("Content-Length", strconv.FormatInt(size, 10))
			return
		}
		if match := r.Header.Get("If-Match"); match != "" && match != tag {
			w.WriteHeader(412)
			return
		}
		bounds, ok := strings.CutPrefix(r.Header.Get("Range"), "bytes=")
		a, b, split := strings.Cut(bounds, "-")
		start, e1 := strconv.ParseInt(a, 10, 64)
		end, e2 := strconv.ParseInt(b, 10, 64)
		if !ok || !split || e1 != nil || e2 != nil || start < 0 || end < start || end >= size || end-start >= 64*1024 {
			h.Set("Content-Range", fmt.Sprintf("bytes */%d", size))
			w.WriteHeader(416)
			return
		}
		count := end - start + 1
		h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, size))
		h.Set("Content-Length", strconv.FormatInt(count, 10))
		w.WriteHeader(206)
		_, _ = io.Copy(w, io.NewSectionReader(f, start, count))
	}
}
