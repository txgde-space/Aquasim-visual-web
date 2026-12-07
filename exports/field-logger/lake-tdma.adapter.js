// Five-node TDMA frames. The MAC header identifies the transmitting station.
// A table row can describe a different station whose report was forwarded.
function decode(bytes) {
  if (bytes.length < 6) throw Error('TDMA header is incomplete')
  const sender = bytes[0] >>> 5
  if (sender < 1 || sender > 5 || (bytes[0] & 31) !== 28) throw Error('Invalid TDMA header')

  const reports = []
  const seen = new Set()
  let offset = 6
  for (const row of bytes.subarray(1, 6)) {
    const node = row >>> 5
    const version = row & 31
    if (node < 1 || node > 5 || seen.has(node)) throw Error('Invalid TDMA station table')
    seen.add(node)
    if (version === 0) continue
    if (offset + 6 > bytes.length) throw Error('Incomplete position report')
    reports.push({
      node, version,
      x: bytes[offset] * 256 + bytes[offset + 1],
      y: bytes[offset + 2] * 256 + bytes[offset + 3],
      vx: (bytes[offset + 4] - 128) / 20,
      vy: (bytes[offset + 5] - 128) / 20
    })
    offset += 6
  }
  if (offset !== bytes.length) throw Error('Unexpected trailing bytes')
  return {sender, kind: 'TDMA 协同信息表', reports}
}
