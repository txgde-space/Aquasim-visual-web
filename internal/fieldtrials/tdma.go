package fieldtrials

import "errors"

var malformedTDMA = errors.New("无法按五节点 TDMA 格式解码")

// The MAC header identifies the transmitter. Each table row identifies the
// source of a report, which can be several hops away from the transmitter.
func decodeTDMA(frame []byte) (*decoded, error) {
	const nodes = 5
	if len(frame) < 1+nodes {
		return nil, malformedTDMA
	}
	sender := int(frame[0] >> 5)
	if sender < 1 || sender > nodes || frame[0]&31 != 7<<2 {
		return nil, malformedTDMA
	}
	d := &decoded{Sender: sender, Kind: "TDMA 协同信息表"}
	var seen [nodes + 1]bool
	states := frame[1+nodes:]
	for _, row := range frame[1 : 1+nodes] {
		node, version := int(row>>5), int(row&31)
		if node < 1 || node > nodes || seen[node] {
			return nil, malformedTDMA
		}
		seen[node] = true
		if version == 0 {
			continue
		}
		if len(states) < 6 {
			return nil, malformedTDMA
		}
		d.Reports = append(d.Reports, decodeKinematics(node, version, states[:6]))
		states = states[6:]
	}
	if len(states) != 0 {
		return nil, malformedTDMA
	}
	return d, nil
}
