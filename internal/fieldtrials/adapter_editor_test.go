package fieldtrials

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAdapterEditor(t *testing.T) {
	s, err := New(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, folder := range []string{"A", "B"} {
		dir := filepath.Join(s.library, folder)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "run.sh"), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	request := func(method, folder, id, body, version string, want int) map[string]any {
		t.Helper()
		path := prefix + "adapters/" + id + "?profile=" + libraryID(folder+"/run")
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if version == "*" {
			req.Header.Set("If-None-Match", "*")
		} else if version != "" {
			req.Header.Set("If-Match", version)
		}
		res := httptest.NewRecorder()
		s.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, res.Code, res.Body)
		}
		var data map[string]any
		if err := json.Unmarshal(res.Body.Bytes(), &data); err != nil {
			t.Fatal(err)
		}
		return data
	}
	const source = "function decode(bytes){ return {sender:bytes[0],kind:'sample'} }"
	preview, _ := json.Marshal(map[string]string{"content": source, "hex": "03 00"})
	if got := request("POST", "A", "local", string(preview), "", 200); got["sender"] != float64(3) {
		t.Fatal(got)
	}
	request("GET", "A", "local", "", "", 404)
	request("PUT", "A", "local", "invalid code !", "*", 400)
	version := request("PUT", "A", "local", source, "*", 200)["version"].(string)
	request("PUT", "A", "local", source, "*", 409)
	request("GET", "B", "local", "", "", 404)
	request("PUT", "A", "raw", source, "*", 400)
	if got := request("GET", "A", "local", "", "", 200); got["content"] != source || got["version"] != version {
		t.Fatal(got)
	}
	request("PUT", "A", "local", source+"\n", version, 200)
	request("PUT", "A", "local", source, version, 409)
	request("PUT", "A", "local", "bad !", "", 409)
	outside := filepath.Join(s.dir, "outside")
	if err := os.WriteFile(outside, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(s.library, "A", "alias.adapter.js")); err != nil {
		t.Fatal(err)
	}
	request("PUT", "A", "alias", source, "*", 400)
}
