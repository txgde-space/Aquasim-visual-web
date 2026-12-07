package field

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestClockCommands(t *testing.T) {
	at := time.Unix(1700000000, 123000000)
	c := DefaultCommands()
	got, e := c.render(at)
	if e != nil || got != "!TA1700000000\r\n" {
		t.Fatal(got, e)
	}
	c.Set = "SET {unix_ms} {iso}"
	c.Ending = "lf"
	got, e = c.render(at)
	if e != nil || !strings.Contains(got, "1700000000123") || !strings.HasSuffix(got, "\n") || strings.Contains(got, "\r") {
		t.Fatal(got, e)
	}
	for _, bad := range []Commands{{"!T?", "!TA123", "crlf"}, {"!T?\n", "!TA{unix}", "crlf"}, {"!T?", "!TA{bad}", "crlf"}, {"!T?", "!TA{unix}", "bogus"}} {
		if bad.validate() == nil {
			t.Fatal("accepted", bad)
		}
	}
}
func TestAtomicBatchRollbackAndExclusivity(t *testing.T) {
	m := newTestManager()
	defer m.Close()
	p := newPort()
	opens := 0
	m.open = func(Config) (Port, error) {
		opens++
		if opens == 2 {
			return nil, errors.New("missing adapter")
		}
		return p, nil
	}
	if _, e := m.OpenAtomicBatch([]Config{testConfig("atomic", "/dev/a"), testConfig("atomic", "/dev/b")}); e == nil {
		t.Fatal("partial open accepted")
	}
	select {
	case <-p.closed:
	default:
		t.Fatal("first adapter leaked")
	}
	if len(m.sessions) != 0 {
		t.Fatal(m.sessions)
	}
	opens = 0
	if _, e := m.OpenAtomicBatch([]Config{testConfig("atomic", "/dev/a"), testConfig("atomic", "/dev/a")}); e == nil {
		t.Fatal("duplicate accepted")
	}
	if opens != 0 {
		t.Fatal("opened before validation")
	}
	m.open = func(Config) (Port, error) { return newPort(), nil }
	useExistingGPSD(m, "/dev/gps")
	if e := m.Connect(testConfig("gps", "/dev/gps")); e != nil {
		t.Fatal(e)
	}
	if _, e := m.OpenAtomicBatch([]Config{testConfig("atomic", "/dev/gps")}); e == nil {
		t.Fatal("GPS port reused")
	}
	if !m.Snapshot().GPS.Connected {
		t.Fatal("batch disconnected GPS")
	}
}
func TestBatchCommonEpochAndObservedState(t *testing.T) {
	m := newTestManager()
	defer m.Close()
	// A custom profile for ordinary connections must not change initial alignment.
	if e := m.SetCommands(Commands{Query: "CUSTOM?", Set: "CUSTOM{unix}", Ending: "lf"}); e != nil {
		t.Fatal(e)
	}
	ports := map[string]*fakePort{}
	m.open = func(c Config) (Port, error) { p := newPort(); ports[c.Port] = p; return p, nil }
	opened, e := m.OpenAtomicBatch([]Config{testConfig("atomic", "/dev/a"), testConfig("atomic", "/dev/b")})
	if e != nil {
		t.Fatal(e)
	}
	result, e := m.SyncAtomicBatch(opened.Devices)
	if e != nil {
		t.Fatal(e)
	}
	at, e := time.Parse(time.RFC3339Nano, result.Target)
	if e != nil {
		t.Fatal(e)
	}
	for _, row := range result.Rows {
		if row.Error != "" || row.SentAt == "" || row.EstimatedWireMS <= 0 {
			t.Fatal(row)
		}
		if !strings.Contains(ports[row.Port].text(), AtomicSetCommand(at)) {
			t.Fatal(ports[row.Port].text())
		}
		if strings.Contains(ports[row.Port].text(), "CUSTOM") {
			t.Fatal("custom profile leaked into initial alignment")
		}
	}
	for _, st := range m.Snapshot().Atomics {
		if st.Connected && (st.ValidTime || st.UTCTime != "" || st.LastSync == nil || st.LastSync.State != "sent") {
			t.Fatal(st)
		}
	}
	if _, e = m.SyncAtomicBatch([]string{opened.Devices[0], opened.Devices[0]}); e == nil {
		t.Fatal("duplicate batch accepted")
	}
	// A batch write may win the port lock before the background query.
	// Let each poller issue its first query while the session is still open.
	for _, p := range ports {
		deadline := time.Now().Add(time.Second)
		for !strings.Contains(p.text(), "!T?\r\n") && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if !strings.Contains(p.text(), "!T?\r\n") {
			t.Fatal("default time query missing", p.text())
		}
	}
	m.Close()
	for _, p := range ports {
		select {
		case <-p.closed:
		default:
			t.Fatal("leaked port")
		}
	}
	if e = m.Connect(testConfig("atomic", "/dev/c")); e == nil {
		t.Fatal("opened after shutdown")
	}
}

func TestAutoClockDirectionAndGuards(t *testing.T) {
	m := newTestManager()
	defer m.Close()
	p := newPort()
	m.open = func(Config) (Port, error) { return p, nil }
	if e := m.Connect(testConfig("atomic", "/dev/auto")); e != nil {
		t.Fatal(e)
	}
	c := AutoSyncConfig{Enabled: true, Device: "atomic", Direction: "atomic-to-system", IntervalSeconds: 60}
	if m.ConfigureAuto(c) == nil {
		t.Fatal("enabled without fresh sample")
	}
	calls := 0
	m.setClock = func(at time.Time) error {
		calls++
		if time.Since(at) > 5*time.Second {
			t.Fatal(at)
		}
		return nil
	}
	m.consume(m.sessions["atomic"], strconv.FormatInt(time.Now().Add(2*time.Second).Unix(), 10))
	if e := m.ConfigureAuto(c); e != nil {
		t.Fatal(e)
	}
	if calls != 1 || m.Snapshot().ClockTools.Auto.LastAction != "system-set" {
		t.Fatal("enabling did not set the clock immediately")
	}
	cancel := m.autoCancel
	m.consume(m.sessions["atomic"], strconv.FormatInt(time.Now().Unix(), 10))
	if !m.autoTick(c, cancel) || calls != 1 || m.Snapshot().ClockTools.Auto.LastAction != "within-resolution" {
		t.Fatal("quantized sample stepped already-close clock")
	}
	if m.SetCommands(DefaultCommands()) == nil {
		t.Fatal("command settings changed during auto sync")
	}
	if _, e := m.SyncAtomicBatch([]string{"atomic"}); e == nil {
		t.Fatal("batch permitted with auto enabled")
	}
	if _, e := m.SyncAtomic("system"); e == nil {
		t.Fatal("manual reverse sync permitted with auto enabled")
	}
	_ = m.ConfigureAuto(AutoSyncConfig{})
	if m.autoTick(c, cancel) {
		t.Fatal("cancelled auto tick applied")
	}
	m.consume(m.sessions["atomic"], strconv.FormatInt(time.Now().Add(2*time.Second).Unix(), 10))
	m.setClock = func(time.Time) error { return errors.New("permission denied") }
	if e := m.ConfigureAuto(c); e == nil || !strings.Contains(e.Error(), "permission") {
		t.Fatal("immediate clock error not returned", e)
	}
	if state := m.Snapshot().ClockTools.Auto; state.Enabled || !strings.Contains(state.Error, "permission") {
		t.Fatal("failed clock write left automation enabled", state)
	}
	c.Direction = "system-to-atomic"
	if e := m.ConfigureAuto(c); e != nil {
		t.Fatal(e)
	}
	if !m.autoTick(c, m.autoCancel) || !strings.Contains(p.text(), "!TA") {
		t.Fatal("system to atomic did not write")
	}
	_ = m.Disconnect("atomic")
	if m.Snapshot().ClockTools.Auto.Enabled {
		t.Fatal("disconnect left automation enabled")
	}
}

func TestAutoClockHTTPImmediateAndPeriodic(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newTestManager()
		defer m.Close()
		m.open = func(Config) (Port, error) { return newPort(), nil }
		var writes []time.Time
		m.setClock = func(target time.Time) error { writes = append(writes, target); return nil }
		if err := m.Connect(testConfig("atomic", "/dev/test-clock")); err != nil {
			t.Fatal(err)
		}
		s := m.sessions["atomic"]
		setSample := func(target time.Time) { m.consume(s, strconv.FormatInt(target.Unix(), 10)) }
		ahead := time.Now().Add(72 * time.Hour)
		setSample(ahead)
		// Old clients still send maxStepSeconds; the current UI omits it.
		body := `{"enabled":true,"direction":"atomic-to-system","device":"atomic","intervalSeconds":60,"maxStepSeconds":60}`
		w := httptest.NewRecorder()
		m.Handler().ServeHTTP(w, httptest.NewRequest("POST", "/api/field/atomic-auto", strings.NewReader(body)))
		var status Status
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &status) != nil || !status.ClockTools.Auto.Enabled ||
			status.ClockTools.Auto.LastAction != "system-set" || len(writes) != 1 || !writes[0].Equal(ahead) {
			t.Fatal(w.Code, w.Body, writes)
		}
		time.Sleep(59 * time.Second)
		if len(writes) != 1 {
			t.Fatal("unexpected write before interval", writes)
		}
		behind := time.Now().Add(-72 * time.Hour)
		setSample(behind)
		time.Sleep(time.Second)
		synctest.Wait()
		if len(writes) != 2 || !writes[1].Equal(behind.Add(time.Second)) {
			t.Fatal("periodic check did not apply large backward correction", writes)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if st := m.Snapshot().ClockTools.Auto; st.Enabled || st.Error == "" || len(writes) != 2 {
			t.Fatal("stale sample was used", st, writes)
		}
	})
}
