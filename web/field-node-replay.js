import {T as h} from './assets/sceneAssetGeometry-YBcFkxAK.js'

// Field stations share UTC milliseconds, while the replay timeline is relative microseconds.
const schema = 'uan-vis-field-node/v1'
const header = /^\s*\{\s*"meta"\s*:\s*\{\s*"schema"\s*:\s*"uan-vis-field-node\/v1"/

export function readFieldNode(text) {
  if (!header.test(text)) return null
  try { return JSON.parse(text) }
  catch (error) {
    // Interrupted recording. Only accept the writer's complete, newline-terminated rows.
    const end = text.lastIndexOf('\n')
    if (end < 0) throw error
    return JSON.parse(text.slice(0, end + 1) + ']}')
  }
}

const validTime = t => Number.isSafeInteger(t) && t > 0 && t <= 8640000000000000

export function mergeFieldNodes(files) {
  if (!files.every(f => f?.meta?.schema === schema)) throw Error('场地节点日志需与仿真日志分开导入')
  const group = files[0].meta.run_id
  if (!group || files.some(f => f.meta.run_id !== group)) throw Error('场地节点日志的场次标识不同')
  const start = Math.min(...files.map(f => f.meta.started))
  const us = wall => (wall - start) * 1000
  const nodes = [], movements = [], packets = [], receives = [], notices = []
  const byBytes = new Map(), owners = new Set()
  let end = start
  for (const file of files) {
    const {node_id: owner, started} = file.meta
    const node = file.nodes?.[0]
    if (!Number.isInteger(owner) || owner < 1 || owner > 65535 || owners.has(owner) ||
        node?.node_id !== owner || file.nodes.length !== 1 || ![node.x,node.y,node.z].every(Number.isFinite) ||
        !validTime(started) || !Array.isArray(file.events)) throw Error('场地节点编号重复或日志头无效')
    owners.add(owner)
    nodes.push(node)
    end = Math.max(end, started)
    let time = us(started), last = [node.x,node.y,node.z], lost = file.captureLost || 0
    if (file.finished == null) notices.push('N'+owner+' 日志快照截至最后一条完整记录')
    else if (validTime(file.finished)) end = Math.max(end,file.finished)
    else throw Error('场地节点结束时间无效')
    for (const row of file.events) {
      if (!row || !validTime(row.at) || row.at < started) throw Error('节点观测时间无效，请检查场次和设备时钟')
      end = Math.max(end,row.at)
      const at = us(row.at)
      if (Array.isArray(row.position)) {
        const pos = row.position
        if (pos.length !== 3 || !pos.every(Number.isFinite) || at < time) throw Error('节点位置或采样时间无效')
        if (at > time) movements.push({node_id:owner, start_us:time,end_us:at,
          from_x:last[0],from_y:last[1],from_z:last[2],to_x:pos[0],to_y:pos[1],to_z:pos[2]})
        last = pos
        time = at
        continue
      }
      if (row.node !== owner || !['tx','rx'].includes(row.direction) || row.result !== 'ok' ||
          typeof row.hex !== 'string' || row.hex.length % 2 || /[^0-9a-f]/i.test(row.hex) ||
          !Number.isSafeInteger(row.airtimeUs) || row.airtimeUs < 0) throw Error('场地节点收发记录无效')
      lost += row.captureLost || 0
      const bytes = row.hex.toLowerCase()
      if (row.direction === 'rx') {
        receives.push({dst:owner, at, duration:row.airtimeUs, bytes})
        continue
      }
      const id = 'N'+owner+'-tx-'+(packets.length+1)
      const tx = {event_id:id,packet_id:id,src:owner,tx_start_us:at,tx_duration_us:row.airtimeUs,
        tx_end_us:at+row.airtimeUs,nextHop:row.nextHop,receivers:[]}
      packets.push(tx)
      // Repeated wire bytes (including retries) do not identify a unique transmission.
      byBytes.set(bytes, byBytes.has(bytes) ? null : tx)
    }
    if (lost) notices.push('N'+owner+' 记录队列溢出 '+lost+' 次')
  }
  const unmatched = []
  for (const rx of receives) {
    const tx = byBytes.get(rx.bytes)
    if (!rx.bytes || !tx || tx.src === rx.dst || (tx.nextHop && tx.nextHop !== rx.dst) ||
        rx.at < tx.tx_start_us || tx.receivers.some(r => r.dst === rx.dst)) {
      unmatched.push({at:rx.at,node:rx.dst})
      continue
    }
    // RX is notified upon delivery. Only its completion is directly observed.
    const begin = Math.max(tx.tx_start_us, rx.at-rx.duration)
    tx.receivers.push({dst:rx.dst,status:'ok',rx_start_us:begin,rx_duration_us:rx.at-begin,rx_end_us:rx.at})
  }
  packets.sort((a,b)=>a.tx_start_us-b.tx_start_us || a.src-b.src)
  unmatched.sort((a,b)=>a.at-b.at)
  const duration = packets.reduce((max,tx)=>Math.max(max,tx.tx_end_us),us(end))
  return {meta:{schema,run_id:group,log_scope:'merged-node',node_log_count:files.length,
    time_unit:'us',distance_unit:'m',sim_end_us:duration,time_precision_us:1000,fieldUnmatched:unmatched,fieldNotices:notices},
    nodes,movements,packets,nodeEvents:[],tx:[],rx:[],parseErrors:[]}
}


export const FieldReplayNotices = {
  props: {meta:Object},
  setup(props) {
    return () => {
      const receives = props.meta?.fieldUnmatched ?? []
      const notices = props.meta?.fieldNotices ?? []
      if (!receives.length && !notices.length) return null
      return h('li',null,[h('details',null,[
        h('summary',null,'场地记录提示 · 未配对接收 '+receives.length+' 条'),
        ...notices.map(note=>h('div',null,note)),
        ...receives.slice(0,50).map(rx=>h('div',null,(rx.at/1e6).toFixed(3)+' s · N'+rx.node+' 收到帧，未配对')),
        receives.length>50 && h('div',null,'显示前 50 条')
      ])])
    }
  }
}
