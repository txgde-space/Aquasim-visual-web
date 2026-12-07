package fieldtrials

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"aquasim-standalone/internal/fieldtrials/decoder"
)

func TestLibraryAdapterSnapshot(t *testing.T) {
	s, err := New(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(s.library, 0700); err != nil {
		t.Fatal(err)
	}
	const id = "lake-tdma"
	const wire = "7ca14060209f03e80000817f000200018080"
	name := id + adapterSuffix
	source, err := os.ReadFile(filepath.Join("..", "..", "exports", "field-logger", name))
	if err != nil {
		t.Fatal(err)
	}
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(s.library, name), source)
	write(filepath.Join(s.library, "lake.json"), []byte(`{"fieldTrial":{"name":"Test lake","adapter":"lake-tdma","launchScript":"./lake.sh"}}`))
	if err := os.Symlink(filepath.Join(s.library, name), filepath.Join(s.library, "linked"+adapterSuffix)); err != nil {
		t.Fatal(err)
	}
	request := func(method, route, payload string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest(method, prefix+route, strings.NewReader(payload)))
		return w
	}
	registry := request("GET", "adapters", "")
	if registry.Code != 200 || !strings.Contains(registry.Body.String(), `"id":"lake-tdma"`) || strings.Contains(registry.Body.String(), "linked") {
		t.Fatal(registry.Body)
	}
	if _, err := adapterSource(s.library, "linked"); err == nil {
		t.Fatal("accepted symlink")
	}
	if _, err := adapterSource(s.library, "../lake-tdma"); err == nil {
		t.Fatal("accepted path")
	}
	payload := `{"profile":"` + libraryID("lake") + `"}`
	created := request("POST", "runs", payload)
	var info run
	if created.Code != 201 || json.Unmarshal(created.Body.Bytes(), &info) != nil || !info.LocalAdapter {
		t.Fatal(created.Code, created.Body)
	}
	dir := filepath.Join(s.dir, "runs", info.ID)
	write(filepath.Join(s.library, name), []byte("function changed() {}"))
	if failed := request("POST", "runs", payload); failed.Code != 400 {
		t.Fatal(failed.Code, failed.Body)
	}
	write(filepath.Join(dir, "frames.jsonl"), []byte(`{"at":1,"node":1,"direction":"rx","result":"ok","hex":"`+wire+`"}`+"\n"))
	export := request("GET", "runs/"+info.ID+"/replay", "")
	rows := strings.Split(strings.TrimSpace(export.Body.String()), "\n")
	var event event
	if export.Code != 200 || len(rows) != 3 || json.Unmarshal([]byte(rows[1]), &event) != nil {
		t.Fatal(export.Code, export.Body)
	}
	b, _ := hex.DecodeString(wire)
	want, _ := decodeTDMA(b)
	if !reflect.DeepEqual(want, event.Decoded) {
		t.Fatalf("decoded=%+v want %+v", event.Decoded, want)
	}
}

func TestLibraryAdapterErrorsKeepFrame(t *testing.T) {
	const line = `{"at":1,"node":2,"direction":"rx","result":"ok","hex":"ff"}`
	for _, body := range []string{
		"while(true){}", "throw Error('bad frame')", "return {sender:0,kind:'bad'}",
		"return {sender:1,kind:'bad',reports:[{node:2}]}",
	} {
		a, err := compileAdapter("test", []byte("function decode(bytes){"+body+"}"))
		if err != nil {
			t.Fatal(err)
		}
		e, err := interpret([]byte(line), a)
		if err != nil || e.Issue == "" || e.Hex != "ff" || e.Decoded != nil {
			t.Fatal(e, err)
		}
	}
}

func TestAdapterResultLimitAndRecovery(t *testing.T) {
	a, err := compileAdapter("size", []byte(`function decode(bytes) {
		return {sender: 1, kind: bytes[0] ? 'a'.repeat(262145) : 'ok'};
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.decode([]byte{1}); err == nil {
		t.Fatal("oversized result accepted")
	}
	if d, err := a.decode([]byte{0}); err != nil || d.Kind != "ok" {
		t.Fatal(d, err)
	}
}

func TestMain(m *testing.M) {
	// Exercise the same standalone helper as the release. Race instrumentation
	// on the parent still checks the pool, pipes, timeouts, and request handlers.
	dir, err := os.MkdirTemp("", "aquasim-worker-test-")
	if err != nil {
		panic(err)
	}
	adapterPool = decoder.NewPool(sync.OnceValues(func() (string, error) {
		path := filepath.Join(dir, "aquasim-test.exe")
		out, err := exec.Command("go", "build", "-o", path, "../..").CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("build adapter worker: %w: %s", err, out)
		}
		return path, nil
	}))
	code := m.Run()
	adapterPool.Close()
	os.RemoveAll(dir)
	os.Exit(code)
}
