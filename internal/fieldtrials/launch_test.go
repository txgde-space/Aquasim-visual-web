//go:build !windows

package fieldtrials

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aquasim-standalone/internal/field"
)

func TestLaunchLifecycle(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s, err := New(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(s.library, 0700); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(s.library, "test lake.sh")
	if err = os.WriteFile(script, []byte("#!/bin/sh\nprintf stdout\nprintf stderr >&2\nprintf local > result.log\nprintf '%s' \"$1\" > \"$AQUASIM_FIELD_LOG\"\nsleep 80 & wait\n"), 0700); err != nil {
		t.Fatal(err)
	}
	profileID := libraryID("test lake")
	work := "../ns3 with spaces"
	start := func(script string) *httptest.ResponseRecorder {
		doc := map[string]any{"profile": profileID, "start": true, "document": map[string]any{"fieldTrial": map[string]any{
			"name": "test", "launchScript": script, "ns3Root": work, "workingDirectory": "unused legacy root", "launchArgs": []string{"${label}"}, "parameters": []map[string]string{{"key": "label", "value": "two words; literal"}}}}}
		b, _ := json.Marshal(doc)
		r := httptest.NewRequest("POST", prefix+"runs", strings.NewReader(string(b)))
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	if w := start("../outside.sh"); w.Code != 400 {
		t.Fatal(w.Code, w.Body)
	}
	if err = os.Symlink(script, filepath.Join(s.library, "alias.sh")); err != nil {
		t.Fatal(err)
	}
	if w := start("alias.sh"); w.Code != 400 {
		t.Fatal(w.Code, w.Body)
	}
	if w := start("./test lake.sh"); w.Code != 400 {
		t.Fatal("missing working directory", w.Code, w.Body)
	}
	project := filepath.Join(s.dir, "ns3 with spaces")
	if err = os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	fix := field.GPSPosition{Latitude: 32.744391, Longitude: 111.583063, ReceivedAt: time.Now().UTC()}
	s.currentPosition = func() *field.GPSPosition { return &fix }
	w := start("./test lake.sh")
	var info run
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &info) != nil {
		t.Fatal(w.Code, w.Body)
	}
	if info.StartGPS == nil || *info.StartGPS != fix {
		t.Fatalf("missing launch GPS fix: %+v", info.StartGPS)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		data, _ := os.ReadFile(info.Log)
		if string(data) == "two words; literal" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("unexpected log: %q", data)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if w := start("./test lake.sh"); w.Code != http.StatusConflict {
		t.Fatal(w.Code, w.Body)
	}
	if b, err := os.ReadFile(filepath.Join(project, "result.log")); err != nil || string(b) != "local" || info.WorkingDir != project {
		t.Fatal("relative output not in configured project", info.WorkingDir, err)
	}
	readOutput := func(query string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest("GET", prefix+"runs/"+info.ID+"/output"+query, nil))
		return w
	}
	for {
		w := readOutput("?offset=0")
		if w.Code == 200 && w.Body.String() == "stdoutstderr" && w.Header().Get("X-Log-Complete") == "false" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("missing live output", w.Code, w.Body)
		}
		time.Sleep(10 * time.Millisecond)
	}
	current, done, err := s.readRun(filepath.Dir(info.Log))
	if err != nil || current.State != "running" || done == nil || current.StartGPS == nil || *current.StartGPS != fix {
		t.Fatal(current, err)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("script did not exit on shutdown")
	}
	final, _, err := s.readRun(filepath.Dir(info.Log))
	if err != nil || final.State != "interrupted" {
		t.Fatal(final, err)
	}
	if w := readOutput("?offset=6"); w.Body.String() != "stderr" || w.Header().Get("X-Next-Offset") != "12" || w.Header().Get("X-Log-Complete") != "true" {
		t.Fatal("resume after exit", w.Body, w.Header())
	}
	if w := readOutput("?download=1"); w.Body.String() != "stdoutstderr" {
		t.Fatal("download", w.Body)
	}
}

func TestStopOnlyRequestedRun(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	s, err := New(ctx, t.TempDir())
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); s.jobs.Wait() })
	start := func(id, profile string) {
		t.Helper()
		dir := filepath.Join(s.dir, "runs", id)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		info := run{ID: id, Profile: profile, State: "running", WorkingDir: dir,
			Command: []string{"/bin/sh", "-c", "echo ready; sleep 80 & wait"}}
		if err := s.startRun(info, dir); err != nil {
			t.Fatal(err)
		}
	}
	stop := func(id string) {
		t.Helper()
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest("POST", prefix+"runs/"+id+"/stop", nil))
		var info run
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &info) != nil || info.ID != id || info.State != "stopped" || info.Finished == 0 {
			t.Fatal(w.Code, w.Body)
		}
	}
	start("first", "swarm")
	start("other", "tdma")
	dir := filepath.Join(s.dir, "runs", "first")
	deadline := time.Now().Add(3 * time.Second)
	for {
		if data, _ := os.ReadFile(filepath.Join(dir, "launch.log")); strings.Contains(string(data), "ready") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("script output missing")
		}
		time.Sleep(10 * time.Millisecond)
	}
	stop("first")
	start("next", "swarm")
	stop("first")
	for _, id := range []string{"next", "other"} {
		info, done, err := s.readRun(filepath.Join(s.dir, "runs", id))
		if err != nil || info.State != "running" || done == nil {
			t.Fatal(info, err)
		}
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("GET", prefix+"runs/first/output", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "ready") || w.Header().Get("X-Log-Complete") != "true" {
		t.Fatal(w.Code, w.Body, w.Header())
	}
}
