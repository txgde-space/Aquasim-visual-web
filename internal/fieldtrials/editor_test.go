package fieldtrials

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectEditor(t *testing.T) {
	s, err := New(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project := t.TempDir()
	s.projects = []string{project}
	file := filepath.Join(project, "mac.cc")
	if err = os.WriteFile(file, []byte("// protocol\r\n"), 0640); err != nil {
		t.Fatal(err)
	}
	call := func(method, path, text, version string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, prefix+"files?path="+url.QueryEscape(path), strings.NewReader(text))
		r.Header.Set("If-Match", version)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	read := call("GET", "mac.cc", "", "")
	var doc struct{ Content, Version string }
	if read.Code != 200 || json.Unmarshal(read.Body.Bytes(), &doc) != nil || doc.Content != "// protocol\r\n" {
		t.Fatal(read.Body)
	}
	if w := call("PUT", "mac.cc", "// changed\r\n", doc.Version); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if w := call("PUT", "mac.cc", "// stale", doc.Version); w.Code != 409 {
		t.Fatal(w.Code)
	}
	b, err := os.ReadFile(file)
	if err != nil || string(b) != "// changed\r\n" {
		t.Fatal(string(b), err)
	}
	if w := call("GET", "../mac.cc", "", ""); w.Code == 200 {
		t.Fatal("accepted invalid path")
	}
	outside := t.TempDir()
	if err = os.Symlink(outside, filepath.Join(project, "linked")); err == nil {
		if err = os.WriteFile(filepath.Join(outside, "private.cc"), []byte("private"), 0600); err != nil {
			t.Fatal(err)
		}
		if w := call("GET", "linked/private.cc", "", ""); w.Code == 200 {
			t.Fatal("followed escaping symlink")
		}
	}
	s.projects = nil
	if w := call("GET", "mac.cc", "", ""); w.Code == 200 {
		t.Fatal("unregistered root")
	}
}

func TestEditorFollowsTrialRoot(t *testing.T) {
	s, err := New(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(s.library, 0700); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(s.dir, "ns3")
	if err = os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	s.projects = []string{project}
	for _, key := range []string{"ns3Root", "workingDirectory"} {
		data, _ := json.Marshal(map[string]any{"fieldTrial": map[string]string{key: "../ns3"}})
		if err = os.WriteFile(filepath.Join(s.library, "trial.json"), data, 0600); err != nil {
			t.Fatal(err)
		}
		if got, err := s.editorDirectory(libraryID("trial"), nil); err != nil || got != project {
			t.Fatalf("%s resolves to %q: %v", key, got, err)
		}
	}
	outside := t.TempDir()
	if _, err = s.editorDirectory(libraryID("trial"), &outside); err == nil {
		t.Fatal("draft root bypassed project authorization")
	}
}

func TestBrowseSelectedNS3RootWithoutProjectFlag(t *testing.T) {
	s, err := New(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project := t.TempDir()
	header := "src/core/model/simulator.h"
	if err := os.MkdirAll(filepath.Join(project, filepath.Dir(header)), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{header, "CMakeLists.txt"} {
		if err := os.WriteFile(filepath.Join(project, name), []byte("// test"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	list := func(root, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest("GET", prefix+"files?root="+url.QueryEscape(root)+"&path="+url.QueryEscape(path), nil))
		return w
	}
	if w := list(project, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"name":"src"`) {
		t.Fatal(w.Body)
	}
	if w := list(project, header); w.Code != 200 || !strings.Contains(w.Body.String(), "// test") {
		t.Fatal(w.Body)
	}
	if w := list(filepath.Dir(project), ""); w.Code != 400 {
		t.Fatal("accepted a non-project directory", w.Code)
	}
	s.projects = []string{t.TempDir()}
	if w := list(project, ""); w.Code != 400 {
		t.Fatal("ignored explicit project list", w.Code)
	}
}
