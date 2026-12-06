package fieldtrials

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNodeCaptureLiveAndDownload(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := New(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(s.dir, "runs", "sample")
	if err = os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err = writeRun(dir, run{ID: "sample", Adapter: "swarm-lake-v1"}); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(s)
	defer server.Close()
	response, err := server.Client().Get(server.URL + prefix + "runs/sample/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	// The browser may connect before ns-3 creates its output.
	header := "{\"meta\":{\"node_id\":3},\"events\":[\n"
	row := `{"at":200,"node":3,"direction":"rx","result":"ok","hex":"7d80014400010002817f"}` + "\n"
	path := filepath.Join(dir, "node3.json")
	if err = os.WriteFile(path, []byte(header+`{"at":150,"position":[1,0,0]}`+"\n,"+row+",{\"at\":"), 0600); err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewScanner(response.Body)
	for lines.Scan() {
		if lines.Text() == "event: invalid" {
			t.Fatal("node file structure counted as an invalid observation")
		}
		if strings.HasPrefix(lines.Text(), "event: frame") {
			break
		}
	}
	if !lines.Scan() || !strings.Contains(lines.Text(), `"sender":3`) {
		t.Fatal("missing decoded modem frame", lines.Err())
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("GET", prefix+"runs/sample/journal", nil))
	if w.Code != 200 || !json.Valid(w.Body.Bytes()) || !strings.Contains(w.Header().Get("Content-Disposition"), "node3.json") {
		t.Fatalf("invalid snapshot %s", w.Body.String())
	}
}
