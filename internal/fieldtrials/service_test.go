package fieldtrials

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompactSwarm(t *testing.T) {
	// Source 3 broadcasts aggregation round 128; N2 version 5 reports XY and signed velocity.
	for _, sample := range []struct{ wire, kind string }{{"7d80014400010002817f", "汇聚报告"}, {"7e0200030401410430084400010002817f", "调度公告"}} {
		p, _ := hex.DecodeString(sample.wire)
		d, e := decodeSwarm(p)
		if e != nil || d.Sender != 3 || d.Kind != sample.kind || len(d.Reports) != 1 {
			t.Fatalf("%s: %+v %v", sample.wire, d, e)
		}
		r := d.Reports[0]
		if r.Node != 2 || r.Version != 5 || r.X != 1 || r.Y != 2 || r.VX != 0.05 || r.VY != -0.05 {
			t.Fatal(r)
		}
		if d.Kind == "调度公告" && (d.NextMS != 4000 || len(d.Relay) != 1 || d.Relay[0].Node != 4 || d.Sink[0].Sources[0] != 1) {
			t.Fatal(d)
		}
	}
	d, err := decodeSwarm([]byte{0x7f, 0xff})
	if err != nil || d.Kind != "重新加入请求" || len(d.Reports) != 0 {
		t.Fatal(d, err)
	}
	for _, wire := range []string{"", "0001", "7d8000", "7eff", "7e0100000000e0", "7d01ff000000008080", "7d014000000000808040000000008080"} {
		b, _ := hex.DecodeString(wire)
		if _, e := decodeSwarm(b); e == nil {
			t.Fatal("accepted", wire)
		}
	}
}
func TestCompactTDMA(t *testing.T) {
	// N3 relays N5 and N4, in wire order. Unknown rows have no position bytes.
	wire, _ := hex.DecodeString("7ca14060209f03e80000817f000200018080")
	d, err := decodeTDMA(wire)
	if err != nil || d.Sender != 3 || len(d.Reports) != 2 ||
		d.Reports[0] != (report{Node: 5, Version: 1, X: 1000, VX: 0.05, VY: -0.05}) ||
		d.Reports[1] != (report{Node: 4, Version: 31, X: 2, Y: 1}) {
		t.Fatalf("unexpected TDMA reports: %+v, %v", d, err)
	}
	for _, invalid := range []string{"7c", "7d20406080a0", "7c2040608080", "7c00406080a0", "7c21406080a0", "7c20406080a000"} {
		frame, _ := hex.DecodeString(invalid)
		if _, err := decodeTDMA(frame); err == nil {
			t.Errorf("accepted invalid frame %s", invalid)
		}
	}
}

func TestRawObservationSurvivesDecodeFailure(t *testing.T) {
	b := []byte(`{"at":1,"node":2,"direction":"rx","result":"ok","hex":"ff"}`)
	for _, a := range adapters {
		e, err := interpret(b, a.ID)
		if err != nil || e.Size != 1 || e.Decoded != nil || (e.Issue != "") != (a.decode != nil) {
			t.Fatal(e, err)
		}
	}
}
func TestFrozenRunDefinition(t *testing.T) {
	svc, err := New(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(svc.dir, "profiles", "swarm-five.json"), builtin, 0600); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	svc.ServeHTTP(w, httptest.NewRequest("POST", prefix+"runs", strings.NewReader(`{"profile":"swarm-five"}`)))
	var v run
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &v) != nil || v.Command[1] != "0" {
		t.Fatal(w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	svc.ServeHTTP(w, httptest.NewRequest("GET", prefix+"runs?profile=swarm-five", nil))
	if !strings.Contains(w.Body.String(), v.ID) {
		t.Fatal(w.Body)
	}
	if err := os.WriteFile(filepath.Join(svc.dir, "profiles", "swarm-five.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	svc.ServeHTTP(w, httptest.NewRequest("GET", prefix+"runs/"+v.ID+"/profile", nil))
	var frozen profile
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &frozen) != nil || frozen.Trial.Name != v.Name {
		t.Fatalf("run lost its launch profile: %d %s", w.Code, w.Body)
	}
}

func TestExportDropsPartialTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "frames.jsonl")
	if err := os.WriteFile(path, []byte("{}\n"+strings.Repeat("x", 6000)), 0600); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	if err := downloadJournal(w, httptest.NewRequest("GET", "/journal", nil), path, "sample"); err != nil {
		t.Fatal(err)
	}
	if w.Body.String() != "{}\n" {
		t.Fatalf("incomplete export: %d bytes", w.Body.Len())
	}
}

func TestLakeReplaySnapshot(t *testing.T) {
	s, err := New(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(s.dir, "runs", "lake")
	if err = os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err = writeRun(dir, run{ID: "lake", Created: 100, Finished: 300, Adapter: "swarm-lake-v1", State: "completed"}); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"profile.json": `{"nodes":[{"id":3}],"fieldTrial":{"observerNodeId":3,"origin":{"latitude":32,"longitude":111}}}`, "frames.jsonl": "bad\n" + `{"at":200,"node":3,"direction":"rx","result":"ok","hex":"7d80014400010002817f"}` + "\npartial"} {
		if err = os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("GET", prefix+"runs/lake/replay", nil))
	rows := strings.Split(strings.TrimSpace(w.Body.String()), "\n")
	if w.Code != 200 || len(rows) != 3 || !strings.Contains(rows[0], `"observerNodeId":3`) || !strings.Contains(rows[0], `"finished":300`) || !strings.Contains(rows[1], `"reports":[{"node":2`) || !strings.Contains(rows[2], `"skipped":2`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
