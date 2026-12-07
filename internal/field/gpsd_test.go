package field

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func newTestManager() *Manager {
	m := NewManager()
	m.gpsd.stopShared = nil
	m.gpsd.dial = func(context.Context, string, string) (net.Conn, error) { return nil, syscall.ECONNREFUSED }
	m.gpsd.claim = func(string) (io.Closer, error) { return io.NopCloser(strings.NewReader("")), nil }
	m.gpsd.launch = func(context.Context, string, Config) (*gpsdProcess, error) {
		return nil, errors.New("test launcher disabled")
	}
	m.gpsd.changeDevice = func(context.Context, gpsdAction, string) error { return errors.New("test registration disabled") }
	m.gpsd.stat = func(string) (os.FileInfo, error) { return nil, nil }
	m.setClock = func(time.Time) error { return errors.New("test clock disabled") }
	return m
}

func TestGPSDConnection(t *testing.T) {
	for _, tc := range []struct{ name, port, devices, selected string }{
		{"no serial settings", "", `[{"path":"/dev/gps0"}]`, "/dev/gps0"},
		{"preferred receiver", "/dev/gps1", `[{"path":"/dev/gps0"},{"path":"/dev/gps1"}]`, "/dev/gps1"},
		{"waiting for receiver", "", "[]", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestManager()
			defer m.Close()
			client, server := net.Pipe()
			defer server.Close()
			m.gpsd.dial = func(context.Context, string, string) (net.Conn, error) { return client, nil }
			m.open = func(Config) (Port, error) { t.Fatal("serial used with gpsd online"); return nil, nil }
			done := make(chan error, 1)
			fix := sentence("GNRMC,123519,A,4807.038,N,01131.000,E,0,0,230394,,,")
			go func() {
				server.SetDeadline(time.Now().Add(3 * time.Second))
				r := bufio.NewReader(server)
				io.WriteString(server, "{\"class\":\"VERSION\"}\r\n")
				if line, err := r.ReadString('\n'); err != nil || line != "?DEVICES;\n" {
					done <- fmt.Errorf("devices request: %q %v", line, err)
					return
				}
				devices := "{\"class\":\"DEVICES\",\"devices\":" + tc.devices + "}\r\n"
				io.WriteString(server, devices)
				want := `?WATCH={"enable":true,"nmea":true`
				if tc.selected != "" {
					want += `,"device":"` + tc.selected + `"`
				}
				if line, err := r.ReadString('\n'); err != nil || line != want+"};\n" {
					done <- fmt.Errorf("watch request: %q %v", line, err)
					return
				}
				_, err := io.WriteString(server, devices+"{\"class\":\"WATCH\",\"enable\":true,\"nmea\":true}\r\n"+fix+"\r\n")
				done <- err
			}()
			w := httptest.NewRecorder()
			m.Handler().ServeHTTP(w, httptest.NewRequest("POST", "/api/field/connect", strings.NewReader(`{"device":"gps","port":"`+tc.port+`"}`)))
			if w.Code != 200 {
				t.Fatal(w.Body.String())
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(time.Second)
			for !m.Snapshot().GPS.ValidTime && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			st := m.Snapshot().GPS
			if !st.Connected || st.Source != "gpsd" || st.Port != tc.selected || !st.FixValid || st.Raw != fix {
				t.Fatal(st)
			}
			if tc.selected != "" && m.Connect(testConfig("atomic", tc.selected)) == nil {
				t.Fatal("shared port accepted")
			}
			server.Close()
			deadline = time.Now().Add(time.Second)
			for m.Snapshot().GPS.Connected && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			if st = m.Snapshot().GPS; st.Connected || st.ValidTime || st.Error == "" {
				t.Fatal(st)
			}
		})
	}
}

// A fresh client/server pair for each connection; the server owns no serial FD.
func fakeGPSD(device string) net.Conn {
	return fakeHotplugGPSD(func() string { return device })
}

func fakeHotplugGPSD(device func() string) net.Conn {
	client, server := net.Pipe()
	go func() {
		defer server.Close()
		r := bufio.NewReader(server)
		fmt.Fprintln(server, `{"class":"VERSION"}`)
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			if line != "?DEVICES;\n" {
				break
			}
			fmt.Fprintf(server, "{\"class\":\"DEVICES\",\"devices\":[{\"path\":%q}]}\n", device())
		}
		fmt.Fprintln(server, `{"class":"WATCH","enable":true,"nmea":true}`)
		io.Copy(io.Discard, server)
	}()
	return client
}

func useExistingGPSD(m *Manager, path string) {
	m.gpsd.dial = func(context.Context, string, string) (net.Conn, error) { return fakeGPSD(path), nil }
}

func TestGPSDStartupElection(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		rejected, busy, launches int
	}{
		{"Web starts first", 3, 0, 1}, {"peer started before recheck", 1, 0, 0},
		{"peer holds lock", 1, 1, 0}, {"peer exited before launch", 3, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestManager()
			defer m.Close()
			cfg := testConfig("gps", "/dev/test-gps")
			dials, claims, starts := 0, 0, 0
			m.gpsd.dial = func(_ context.Context, network, addr string) (net.Conn, error) {
				if network != "tcp" || addr != "127.0.0.1:2947" {
					t.Fatal(network, addr)
				}
				dials++
				if dials <= tc.rejected {
					return nil, syscall.ECONNREFUSED
				}
				return fakeGPSD(cfg.Port), nil
			}
			var lock *fakePort
			m.gpsd.claim = func(port string) (io.Closer, error) {
				claims++
				if claims <= tc.busy {
					return nil, syscall.EADDRINUSE
				}
				lock = newPort()
				return lock, nil
			}
			m.gpsd.launch = func(_ context.Context, port string, c Config) (*gpsdProcess, error) {
				if port != "2947" || c != cfg || lock == nil {
					t.Fatal(port, c, lock)
				}
				starts++
				return nil, nil
			}
			m.open = func(Config) (Port, error) { t.Fatal("Web opened GPS serial directly"); return nil, nil }
			if err := m.Connect(cfg); err != nil {
				t.Fatal(err)
			}
			if starts != tc.launches || m.Snapshot().GPS.Source != "gpsd" {
				t.Fatal(starts, m.Snapshot().GPS)
			}
			if lock != nil {
				select {
				case <-lock.closed:
				default:
					t.Fatal("startup lock leaked")
				}
			}
		})
	}
}

func TestGPSDStartupErrors(t *testing.T) {
	m := newTestManager()
	defer m.Close()
	cfg := testConfig("gps", "/dev/test")
	if err := m.Connect(Config{Device: "gps"}); err == nil || !strings.Contains(err.Error(), "选择 GPS 串口") {
		t.Fatal(err)
	}
	if err := m.Connect(cfg); err == nil || !strings.Contains(err.Error(), "test launcher disabled") {
		t.Fatal(err)
	}
	m.gpsd.dial = func(context.Context, string, string) (net.Conn, error) { return nil, syscall.EACCES }
	m.gpsd.claim = func(string) (io.Closer, error) { t.Fatal("acquired lock without ECONNREFUSED"); return nil, nil }
	if err := m.Connect(cfg); !errors.Is(err, syscall.EACCES) {
		t.Fatal(err)
	}
}

func TestGPSDSubscriptionFailure(t *testing.T) {
	m := newTestManager()
	defer m.Close()
	client, server := net.Pipe()
	defer server.Close()
	m.gpsd.dial = func(context.Context, string, string) (net.Conn, error) { return client, nil }
	m.open = func(Config) (Port, error) { t.Fatal("opened serial after gpsd error"); return nil, nil }
	go func() {
		r := bufio.NewReader(server)
		io.WriteString(server, "{\"class\":\"VERSION\"}\n")
		r.ReadString('\n')
		io.WriteString(server, "{\"class\":\"DEVICES\",\"devices\":[{\"path\":\"/dev/gps-test\"}]}\n")
		r.ReadString('\n')
		io.WriteString(server, "{\"class\":\"ERROR\",\"message\":\"fixture error\"}\n")
	}()
	if err := m.Connect(testConfig("gps", "/dev/gps-test")); err == nil || !strings.Contains(err.Error(), "fixture error") || m.Snapshot().GPS.Connected {
		t.Fatal(err)
	}
}

func TestGPSDDisconnectDuringElection(t *testing.T) {
	m := newTestManager()
	defer m.Close()
	waiting := make(chan struct{})
	var once sync.Once
	m.gpsd.claim = func(string) (io.Closer, error) {
		once.Do(func() { close(waiting) })
		return nil, syscall.EADDRINUSE
	}
	result := make(chan error, 1)
	cfg := testConfig("gps", "/dev/test-gps")
	go func() { result <- m.Connect(cfg) }()
	<-waiting
	if m.Snapshot().GPS.Connected {
		t.Fatal("published a pending connection")
	}
	if err := m.Disconnect("gps"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("disconnect failed to cancel pending start")
	}
	useExistingGPSD(m, cfg.Port)
	if err := m.Connect(cfg); err != nil {
		t.Fatal(err)
	}
}

func TestGPSDExplicitPortNeverFallsBack(t *testing.T) {
	m := newTestManager()
	defer m.Close()
	useExistingGPSD(m, "/dev/ttyUSB0")
	err := m.Connect(testConfig("gps", "/dev/missing"))
	if !errors.Is(err, errGPSDeviceMissing) || m.Snapshot().GPS.Connected {
		t.Fatalf("GPS: %v", err)
	}
}

func TestGPSDHotplug(t *testing.T) {
	for _, samePort := range []bool{true, false} {
		t.Run(fmt.Sprintf("same port %t", samePort), func(t *testing.T) {
			const oldPort = "/dev/ttyUSB0"
			newPort := "/dev/ttyUSB1"
			if samePort {
				newPort = oldPort
			}
			m := newTestManager()
			defer m.Close()
			dir := t.TempDir()
			m.gpsd.stat = func(path string) (os.FileInfo, error) { return os.Stat(filepath.Join(dir, filepath.Base(path))) }
			var listed atomic.Value
			listed.Store(oldPort)
			m.gpsd.dial = func(context.Context, string, string) (net.Conn, error) {
				return fakeHotplugGPSD(func() string { return listed.Load().(string) }), nil
			}
			added, removed := 0, 0
			m.gpsd.changeDevice = func(ctx context.Context, action gpsdAction, path string) error {
				if path != newPort {
					t.Fatalf("registered %q, want %q", path, newPort)
				}
				if action == gpsdRemove {
					removed++
					listed.Store("/dev/other-gps")
					return nil
				}
				added++
				listed.Store(path)
				// Simulate udev getting there first and gpsd rejecting the duplicate.
				return errors.New("already active")
			}
			connect := func(port string) {
				t.Helper()
				w := httptest.NewRecorder()
				m.Handler().ServeHTTP(w, httptest.NewRequest("POST", "/api/field/connect", strings.NewReader(fmt.Sprintf(`{"device":"gps","port":%q}`, port))))
				if s := m.Snapshot().GPS; w.Code != 200 || !s.Connected || s.Port != port {
					t.Fatalf("connect %s: %d %s, state %+v", port, w.Code, w.Body.String(), s)
				}
			}
			old := filepath.Join(dir, filepath.Base(oldPort))
			if err := os.WriteFile(old, nil, 0600); err != nil {
				t.Fatal(err)
			}
			connect(oldPort)
			// Keep the old inode and the gpsd TCP connection alive during the swap.
			if err := os.Rename(old, old+".removed"); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, filepath.Base(newPort)), nil, 0600); err != nil {
				t.Fatal(err)
			}
			if !samePort {
				listed.Store("/dev/other-gps")
			}
			deadline := time.Now().Add(3 * time.Second)
			for m.Snapshot().GPS.Connected && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			if s := m.Snapshot().GPS; s.Connected || s.FixValid || s.ValidTime || !strings.Contains(s.Error, "拔出或更换") {
				t.Fatal(s)
			}
			connect(newPort)
			if err := m.Disconnect("gps"); err != nil {
				t.Fatal(err)
			}
			connect(newPort)
			if added != 1 || (removed == 1) != samePort {
				t.Fatalf("added %d times, removed %d times", added, removed)
			}
		})
	}
}

func TestGPSDHotplugRespectsReservedPorts(t *testing.T) {
	m := newTestManager()
	defer m.Close()
	const path = "/dev/ttyUSB1"
	m.open = func(Config) (Port, error) { return newPort(), nil }
	useExistingGPSD(m, path)
	m.gpsd.changeDevice = func(context.Context, gpsdAction, string) error {
		t.Fatal("changed a port in use by the clock")
		return nil
	}
	if err := m.Connect(testConfig("atomic", path)); err != nil {
		t.Fatal(err)
	}
	for _, selection := range []string{path, ""} {
		if err := m.Connect(testConfig("gps", selection)); err == nil || !strings.Contains(err.Error(), "占用") {
			t.Fatalf("selection %q: %v", selection, err)
		}
	}
}

func TestGPSDControlAdd(t *testing.T) {
	for _, reply := range []string{"OK", `{"class":"ACK"}`, `{"class":"ERROR"}`} {
		client, server := net.Pipe()
		done := make(chan string, 1)
		go func() {
			defer server.Close()
			line, _ := bufio.NewReader(server).ReadString('\n')
			done <- line
			fmt.Fprintln(server, reply)
		}()
		err := sendGPSDControl(context.Background(), client, gpsdAdd, "/dev/ttyUSB1")
		client.Close()
		if line := <-done; line != "+/dev/ttyUSB1\r\n" || (err != nil) != strings.Contains(reply, "ERROR") {
			t.Fatalf("command %q, reply %q, error %v", line, reply, err)
		}
	}
}

func TestGPSDSharedDisconnect(t *testing.T) {
	for _, shutdown := range []bool{false, true} {
		m := newTestManager()
		useExistingGPSD(m, "/dev/test-gps")
		stopped := 0
		m.gpsd.stopShared = func(conn net.Conn) error { stopped++; return syscall.EPERM }
		if err := m.Connect(testConfig("gps", "/dev/test-gps")); err != nil {
			t.Fatal(err)
		}
		if shutdown {
			m.Close()
			if stopped != 0 {
				t.Fatal("service shutdown terminated an external gpsd")
			}
		} else {
			w := httptest.NewRecorder()
			m.Handler().ServeHTTP(w, httptest.NewRequest("POST", "/api/field/disconnect", strings.NewReader(`{"device":"gps"}`)))
			if w.Code == 200 || stopped != 1 || m.Snapshot().GPS.Connected || !strings.Contains(w.Body.String(), "结束共享 gpsd 失败") {
				t.Fatal(stopped, w.Body.String())
			}
			m.Close()
		}
	}
}
