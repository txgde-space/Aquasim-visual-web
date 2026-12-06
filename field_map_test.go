package main

import (
	"bytes"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestFieldMapPageReads(t *testing.T) {
	dir := t.TempDir()
	h := defaultFieldMap(dir)
	request := func(method, rng, etag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/field/map/default", nil)
		r.Header.Set("Range", rng)
		r.Header.Set("If-Match", etag)
		w := httptest.NewRecorder()
		h(w, r)
		return w
	}
	if request("HEAD", "", "").Code != 404 {
		t.Fatal("missing map")
	}
	data := append(bytes.Repeat([]byte("x"), 65536), []byte("end")...)
	if err := os.WriteFile(filepath.Join(dir, "default.mbtiles"), data, 0600); err != nil {
		t.Fatal(err)
	}
	meta := request("HEAD", "", "")
	tag := meta.Header().Get("ETag")
	if meta.Code != 200 || tag == "" || meta.Header().Get("Content-Length") != "65539" || meta.Body.Len() != 0 {
		t.Fatal(meta)
	}
	page := request("GET", "bytes=65536-65538", tag)
	if page.Code != 206 || page.Body.String() != "end" {
		t.Fatal(page)
	}
	for _, rng := range []string{"", "bytes=0-65536", "bytes=65539-65540", "bytes=2-1", "bytes=0-1,3-4"} {
		if request("GET", rng, tag).Code != 416 {
			t.Fatal(rng)
		}
	}
	if request("GET", "bytes=0-0", "old").Code != 412 {
		t.Fatal("mixed map versions")
	}
}
