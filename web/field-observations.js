const resultNames={ok:'', 'crc-error':'CRC 校验失败','short-frame':'帧过短','short-write':'串口短写','write-error':'串口写入失败'}
export function summary(e) {
  if(e.result!=='ok') return 'N'+e.node+' '+(resultNames[e.result]||e.result)
  if(e.direction==='tx' && e.nextHop) return 'N'+e.node+' 发往 N'+e.nextHop
  if(e.direction==='tx') return 'N'+e.node+(e.stage==='phy'?' 驱动已接收发送请求':' 已写入声通机')
  return e.decoded ? 'N'+e.decoded.sender+' → N'+e.node+' · '+e.decoded.kind : 'N'+e.node+' 收到一帧'
}
export function applyReports(map,e) {
  const local=map.get(e.node)
  if(!local?.local)map.set(e.node,{...local,node:e.node,local:true})
  if(e.result!=='ok')return
  for(const report of e.decoded?.reports||[]) {
    if(e.direction!=='rx' && report.node!==e.node)continue
    const old=map.get(report.node)
    if(old?.version==null || report.version>old.version || (report.version===old.version && e.at>=old.at)) {
      const {vx,vy}=report
      const direction=Number.isFinite(vx)&&Number.isFinite(vy)&&(vx!==0||vy!==0)
        ? {x:vx,y:vy} : old?.motionDirection
      map.set(report.node,{...old,...report,motionDirection:direction,at:e.at,via:e.decoded.sender})
    }
  }
}

export function observerId(ids,configured){
    if(!ids.length)return configured
    if(ids.length===1)return ids[0]
    return ids.includes(configured)?configured:null
}

export function observedNodes(reports,id,planned,localPosition){
    const states=new Map(reports)
    if(id && !states.has(id)){
      states.set(id,{node:id,local:true})
    }
    const items=[]
    for(const p of states.values()){
      const config=planned.get(p.node)
      const fix=p.node===id?localPosition:null
      const position=fix??(p.version!=null?p:p.local?config:null)
      if(!Number.isFinite(position?.x)||!Number.isFinite(position?.y))continue
      const positionSource=fix?.positionSource??(p.version!=null?'协议报告 · N'+p.node+' · 版本 '+p.version:
        '本机节点 · 启动时配置的坐标')
      items.push({node_id:p.node,name:config?.name||'N'+p.node,role:config?.role||'node',
        modelType:config?.modelType,modelColor:config?.modelColor,positionSource,
        motionDirection:fix?.motionDirection??p.motionDirection,
        x:position.x,y:position.y,z:position.z??config?.z??0})
    }
    return items
}
