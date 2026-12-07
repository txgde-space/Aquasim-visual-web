// Decoder for the Swarm lake compact broadcast format. All times in a schedule
// are on the protocol clock. A state record does not carry the source TX time.
package fieldtrials

import (
	"encoding/binary"
	"errors"
)

type adapter struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Editable bool   `json:"editable,omitempty"`
	decode   func([]byte) (*decoded, error)
}

// The same registry serves the selector, validates runs and dispatches decoding.
var adapters = []adapter{
	{"raw", "基础收发", false, nil},
	{"swarm-lake-v1", "Swarm · 五节点", false, decodeSwarm},
	{"tdma-lake-v1", "TDMA · 五节点", false, decodeTDMA},
}

func findAdapter(id string) (adapter, bool) {
	for _, a := range adapters {
		if a.ID == id {
			return a, true
		}
	}
	return adapter{}, false
}

type report struct {
	Node    int     `json:"node"`
	Version int     `json:"version"`
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
	VX      float64 `json:"vx"`
	VY      float64 `json:"vy"`
}

// Both five-node lake codecs use metre coordinates and biased 0.05 m/s velocities.
func decodeKinematics(node, version int, state []byte) report {
	return report{
		Node: node, Version: version,
		X: float64(binary.BigEndian.Uint16(state[:2])), Y: float64(binary.BigEndian.Uint16(state[2:4])),
		VX: float64(int(state[4])-128) / 20, VY: float64(int(state[5])-128) / 20,
	}
}

type slot struct {
	Node    int   `json:"node"`
	Offset  int   `json:"offsetMs"`
	Sources []int `json:"sources,omitempty"`
}
type decoded struct {
	Sender         int      `json:"sender"`
	Kind           string   `json:"kind"`
	Round          *uint32  `json:"round,omitempty"`
	Reports        []report `json:"reports,omitempty"`
	Sink           []slot   `json:"sink,omitempty"`
	Relay          []slot   `json:"relay,omitempty"`
	DistributionMS int      `json:"distributionMs,omitempty"`
	NextMS         int      `json:"nextMs,omitempty"`
}

var malformed = errors.New("无法按五节点 Swarm 格式解码")

func decodeSwarm(p []byte) (*decoded, error) {
	if len(p) == 0 {
		return nil, malformed
	}
	d := &decoded{Sender: int(p[0] >> 5)}
	kind := p[0] & 3
	if d.Sender < 1 || d.Sender > 5 || p[0]&28 != 28 || kind == 0 {
		return nil, malformed
	}
	p = p[1:]
	if kind != 3 {
		round, n := binary.Uvarint(p)
		if n <= 0 || n > 5 || round > 0xffffffff || (n > 1 && p[n-1] == 0) {
			return nil, malformed
		}
		v := uint32(round)
		d.Round = &v
		p = p[n:]
	}
	switch kind {
	case 1:
		d.Kind = "汇聚报告"
	case 2:
		d.Kind = "调度公告"
		if len(p) < 4 {
			return nil, malformed
		}
		d.DistributionMS = int(binary.BigEndian.Uint16(p)) * 1000
		d.NextMS = d.DistributionMS + int(p[2])*250
		count := int(p[3])
		p = p[4:]
		if count > 5 || len(p) < count*2+1 {
			return nil, malformed
		}
		seen := map[int]bool{}
		for i := 0; i < count; i++ {
			n := int(p[0] >> 5)
			if n < 1 || n > 5 || seen[n] {
				return nil, malformed
			}
			seen[n] = true
			s := slot{Node: n, Offset: int(p[1]) * 250}
			for j := 0; j < 5; j++ {
				if p[0]&(1<<j) != 0 {
					s.Sources = append(s.Sources, j+1)
				}
			}
			d.Sink = append(d.Sink, s)
			p = p[2:]
		}
		count = int(p[0] >> 5)
		width := (3*(1+count) + 7) / 8
		if count > 5 || len(p) < width+count {
			return nil, malformed
		}
		packed := 0
		for _, v := range p[:width] {
			packed = packed<<8 | int(v)
		}
		p = p[width:]
		padding := 8*width - 3*(count+1)
		if packed&((1<<padding)-1) != 0 {
			return nil, malformed
		}
		packed >>= padding
		clear(seen)
		for i := 0; i < count; i++ {
			n := (packed >> (3 * (count - i - 1))) & 7
			if n < 1 || n > 5 || seen[n] {
				return nil, malformed
			}
			seen[n] = true
			d.Relay = append(d.Relay, slot{Node: n, Offset: int(p[i]) * 250})
		}
		p = p[count:]
	case 3:
		d.Kind = "重新加入请求"
		// The current lake MAC recognizes this header but does not consume its payload.
		return d, nil
	}
	if len(p)%7 != 0 || len(p) > 35 {
		return nil, malformed
	}
	seen := map[int]bool{}
	for len(p) > 0 {
		n := int(p[0] >> 5)
		if n < 1 || n > 5 || seen[n] {
			return nil, malformed
		}
		seen[n] = true
		d.Reports = append(d.Reports, decodeKinematics(n, int(p[0]&31)+1, p[1:7]))
		p = p[7:]
	}
	return d, nil
}
