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

func TestExperimentFolders(t *testing.T) {
	s, err := New(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write := func(dir, name, content string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	call := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest(method, prefix+path, strings.NewReader(body)))
		return w
	}
	doc := `{"fieldTrial":{"name":"lake","adapter":"wire","launchScript":"./run.sh"}}`
	for _, folder := range []string{"one", "two"} {
		dir := filepath.Join(s.library, folder)
		write(dir, "experiment.json", doc)
		write(dir, "run.sh", "#!/bin/sh\n")
		write(dir, "wire.adapter.js", "function decode(){return {sender:1,kind:'"+folder+"'}}")
		write(dir, folder+".adapter.js", "")
		write(dir, "compile_commands.json", "[]")
		write(filepath.Join(dir, "src"), "ignore.sh", "")
	}
	entries, err := s.sources()
	if err != nil || len(entries) != 2 {
		t.Fatalf("entries=%v err=%v", entries, err)
	}
	for _, folder := range []string{"one", "two"} {
		key := libraryID(folder + "/experiment")
		dir := filepath.Join(s.library, folder)
		w := call("GET", "adapters?profile="+key, "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"id":"`+folder+`"`) || strings.Contains(w.Body.String(), `"id":"`+map[string]string{"one": "two", "two": "one"}[folder]+`"`) {
			t.Fatal(w.Body)
		}
		dot := "."
		if got, err := s.editorDirectory(key, &dot); err != nil || got != dir {
			t.Fatal(got, err)
		}
		w = call("GET", "directories?profile="+key, "")
		var location struct{ Path string }
		if json.Unmarshal(w.Body.Bytes(), &location) != nil || location.Path != dir {
			t.Fatal(w.Body)
		}
		w = call("POST", "runs", `{"profile":"`+key+`"}`)
		var info run
		if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &info) != nil || info.Command[0] != filepath.Join(dir, "run.sh") {
			t.Fatal(w.Code, w.Body)
		}
		a, err := runAdapter(filepath.Join(s.dir, "runs", info.ID), info)
		if err != nil {
			t.Fatal(err)
		}
		got, err := a.decode([]byte{1})
		if err != nil || got.Kind != folder {
			t.Fatal(got, err)
		}
		if _, err := libraryScript(dir, "../two/run.sh"); folder == "one" && err == nil {
			t.Fatal("accepted another experiment's script")
		}
		w = call("POST", "profiles", `{"copyFrom":"`+key+`","document":`+doc+`}`)
		var copy entry
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &copy) != nil || copy.Folder != folder {
			t.Fatal(w.Code, w.Body)
		}
	}
	w := call("POST", "profiles", `{"document":`+doc+`}`)
	var created entry
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &created) != nil || created.Folder != "lake" {
		t.Fatal(w.Code, w.Body)
	}
	if _, err := os.Stat(filepath.Join(s.library, "lake", "experiment.json")); err != nil {
		t.Fatal(err)
	}
}
