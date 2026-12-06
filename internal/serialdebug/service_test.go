package serialdebug

import (
	"bytes"
	"net/http/httptest"
	"strings"
	"testing"
)

type memoryPort struct{ bytes.Buffer }

func (*memoryPort) Close() error { return nil }

func TestWriteWireBytes(t *testing.T) {
	for _, tt := range []struct{ encoding, ending, input, want string }{
		{"utf-8", "CRLF", "温度", "温度\r\n"},
		{"utf-16le", "LF", "A", "A\x00\n"},
		{"gb18030", "none", "中", "\xd6\xd0"},
		{"big5", "none", "中", "\xa4\xa4"},
		{"shift_jis", "none", "あ", "\x82\xa0"},
		{"", "CRLF", "\x00\xff", "\x00\xff"},
	} {
		t.Run(tt.encoding, func(t *testing.T) {
			port := &memoryPort{}
			s := service{sessions: map[string]*session{"session": {port: port}}}
			r := httptest.NewRequest("POST", "/api/serial-debug/write", strings.NewReader(tt.input))
			r.Header.Set("X-Serial-Session", "session")
			r.Header.Set("X-Serial-Encoding", tt.encoding)
			r.Header.Set("X-Serial-Ending", tt.ending)
			w := httptest.NewRecorder()
			s.write(w, r)
			if w.Code >= 300 || port.String() != tt.want {
				t.Fatalf("%d wire %x, want %x", w.Code, port.Bytes(), tt.want)
			}
			if tt.encoding != "" && w.Body.String() != tt.want {
				t.Fatalf("wire echo %x", w.Body.Bytes())
			}
		})
	}
}

func TestRejectUnencodableAndOversizeText(t *testing.T) {
	for _, test := range []struct{ charset, input string }{{"ascii", "中"}, {"utf-8", string([]byte{0xff})}, {"utf-16le", strings.Repeat("A", 32768)}} {
		if _, err := encodeText([]byte(test.input), test.charset, "CRLF"); err == nil {
			t.Fatalf("accepted invalid %s payload", test.charset)
		}
	}
}
