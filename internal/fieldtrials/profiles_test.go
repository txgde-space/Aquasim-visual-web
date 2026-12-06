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

func TestScriptLibrarySeparateSaves(t *testing.T) {
	root := t.TempDir()
	svc, err := New(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(svc.library, 0755); err != nil {
		t.Fatal(err)
	}
	script := "五节点 湖试.sh"
	if err = os.WriteFile(filepath.Join(svc.library, script), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	call := func(method, path, body string) string {
		t.Helper()
		w := httptest.NewRecorder()
		svc.ServeHTTP(w, httptest.NewRequest(method, prefix+path, strings.NewReader(body)))
		if w.Code != 200 {
			t.Fatalf("%d: %s", w.Code, w.Body)
		}
		return w.Body.String()
	}
	key := libraryID("五节点 湖试")
	if !strings.Contains(call("GET", "profiles", ""), key) {
		t.Fatal("script missing")
	}
	var doc map[string]any
	json.Unmarshal([]byte(call("GET", "profiles/"+key, "")), &doc)
	if doc["fieldTrial"].(map[string]any)["launchScript"] != "./"+script {
		t.Fatal(doc)
	}
	doc["nodes"] = []any{map[string]any{"id": 1, "x": 20}}
	doc["editor"] = map[string]any{"version": 3, "nodes": []any{map[string]any{"node_id": 1, "x": 20}}}
	post := func(scope string) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"id": key, "scope": scope, "document": doc})
		call("POST", "profiles", string(body))
	}
	post("parameters")
	var after map[string]any
	load := func() {
		t.Helper()
		data, e := os.ReadFile(filepath.Join(svc.library, "五节点 湖试.json"))
		if e != nil {
			t.Fatal(e)
		}
		if err := json.Unmarshal(data, &after); err != nil {
			t.Fatal(err)
		}
	}
	load()
	if len(after["nodes"].([]any)) != 0 {
		t.Fatal("parameter save changed topology")
	}
	doc["fieldTrial"].(map[string]any)["name"] = "未保存"
	post("topology")
	load()
	if len(after["nodes"].([]any)) != 1 || after["fieldTrial"].(map[string]any)["name"] == "未保存" {
		t.Fatal(after)
	}
	if b, _ := os.ReadFile(filepath.Join(svc.library, script)); string(b) != "original" {
		t.Fatal("script modified")
	}
}

func TestLegacySampleListing(t *testing.T) {
	svc, err := New(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(svc.dir, "profiles", "swarm-five.json")
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("unexpected sample on startup: %v", err)
	}
	for _, tc := range []struct {
		data []byte
		want int
	}{{builtin, 0}, {[]byte(strings.Replace(string(builtin), "Swarm 五节点湖试", "湖试 A", 1)), 1}} {
		if err := os.WriteFile(path, tc.data, 0600); err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		svc.ServeHTTP(w, httptest.NewRequest("GET", prefix+"profiles", nil))
		var entries []entry
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &entries) != nil || len(entries) != tc.want {
			t.Fatal(w.Code, w.Body)
		}
	}
}
