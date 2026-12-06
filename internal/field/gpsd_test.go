package field

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func newTestManager() *Manager {
	m := NewManager()
	m.gpsd.dial = func(context.Context, string, string) (net.Conn, error) { return nil, syscall.ECONNREFUSED }
	m.gpsd.claim = func(string) (io.Closer, error) { return io.NopCloser(strings.NewReader("")), nil }
	m.gpsd.launch = func(context.Context, string, Config) error { return errors.New("test launcher disabled") }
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
	client, server := net.Pipe()
	go func() {
		defer server.Close()
		r := bufio.NewReader(server)
		fmt.Fprintln(server, `{"class":"VERSION"}`)
		if _, err := r.ReadString('\n'); err != nil {
			return
		}
		fmt.Fprintf(server, "{\"class\":\"DEVICES\",\"devices\":[{\"path\":%q}]}\n", device)
		if _, err := r.ReadString('\n'); err != nil {
			return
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
			m.gpsd.launch = func(_ context.Context, port string, c Config) error {
				if port != "2947" || c != cfg || lock == nil {
					t.Fatal(port, c, lock)
				}
				starts++
				return nil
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
