import {summary,applyReports,observerId,observedNodes} from './field-observations.js'
// Field playback uses reception time. An animation is an observation at this node.
import {at as ref, T as h, Z as watch, z as onUnmounted, w as computed} from './assets/sceneAssetGeometry-YBcFkxAK.js'
import {motionMs} from './field-packet-motion.js'
import {projectFix, useFieldGPS, gpsLocated, gpsBearing} from './field-trial.js'
import {api,post,btn} from './field-library.js'

const storageKey='aquasim_field_library_selection_v1'
const utc = ms => new Date(ms).toISOString().slice(11,19)
export const launchStates = {running:'试验运行中',completed:'试验已完成',stopped:'试验已停止',failed:'启动脚本执行失败',interrupted:'试验已中断'}
export function setupPlayback(editor,project) {
  let saved=''
  try {saved=localStorage.getItem(storageKey)||''} catch {}
  const selected=ref(saved), runs=ref([]), run=ref(null), issue=ref(''), status=ref(''), busy=ref(false)
  const snapshot=ref(null), checking=ref(false)
  const running=computed(()=>run.value?.state==='running')
  const gps=useFieldGPS(), lastLocalFix=ref(null), lastLocalDirection=ref(null)
  watch([()=>running.value ? run.value.id : null, gps], ([id,fix], [previousId])=>{
    if(id!==previousId){
      lastLocalFix.value=null
      lastLocalDirection.value=null
    }
    if(!id || !gpsLocated(fix))return
    lastLocalFix.value=fix
    const bearing=gpsBearing(fix)
    if(bearing!==null){
      const radians=bearing*Math.PI/180
      lastLocalDirection.value={x:Math.sin(radians),y:Math.cos(radians)}
    }
  },{flush:'sync'})
  const locked=computed(()=>running.value||busy.value||checking.value)
  const tick=ref(Date.now()), flashes=ref([]), latest=ref(null), reports=ref(new Map())
  let clockDelta=0, source, pending, disposed=false, newestID=''
  let generation=0
  const setSource = (info,document=null) => {
    source?.close();source=null;run.value=info
    snapshot.value=document
    flashes.value=[];latest.value=null;reports.value=new Map()
    newestID='';clockDelta=0
    issue.value='';status.value=''
    if(info?.state!=='running')return
    const stream=new EventSource('/api/field/trials/runs/'+info.id+'/stream')
    source=stream
    if(info.state==='running'&&!document){
      api('runs/'+info.id+'/profile',{signal:pending.signal}).then(doc=>{
        if(stream===source)snapshot.value=doc
      }).catch(err=>{if(stream===source&&!disposed)issue.value=err.message})
    }
    stream.onopen=()=>{if(stream===source)status.value='日志已连接'}
    stream.onerror=()=>{if(stream===source)status.value='连接中断，正在重连'}
    stream.addEventListener('launch',e=>{
      if(stream!==source)return
      const info=JSON.parse(e.data)
      run.value=info
      runs.value=runs.value.map(item=>item.id===info.id?info:item)
      if(info.state!=='running'){
        stream.close();source=null
        flashes.value=[];reports.value=new Map();latest.value=null
      }
    })
    stream.addEventListener('clock',e=>{if(stream===source)clockDelta=Number(e.data)-Date.now()})
    stream.addEventListener('invalid',()=>{if(stream===source)issue.value='节点日志含无效记录，已跳过'})
    stream.addEventListener('frame',e=>{
      if(stream!==source || e.lastEventId===newestID)return
      newestID=e.lastEventId
      const f={...JSON.parse(e.data),id:newestID}
      if(f.captureLost)issue.value='采集队列溢出，缺少 '+f.captureLost+' 条记录'
      applyReports(reports.value,f)
      if(f.at+motionMs<=displayTime())return
      if(!latest.value || f.at>=latest.value.at)latest.value=f
      if(f.direction==='tx' && f.result==='ok'){
        const previous=flashes.value.find(frame=>frame.node===f.node)
        if(previous && previous.at>f.at)return
        flashes.value=[...flashes.value.filter(frame=>frame.node!==f.node),f]
        if(!animation)animation=requestAnimationFrame(animate)
      }
    })
  }
  watch(selected,async id=>{
    const current=++generation
    pending?.abort();pending=new AbortController()
    try{if(id)localStorage.setItem(storageKey,id);else localStorage.removeItem(storageKey)}catch{}
    setSource(null);runs.value=[];busy.value=false
    checking.value=!!id
    if(!id)return
    try{const list=await api('runs?profile='+encodeURIComponent(id),{signal:pending.signal})
      if(current===generation&&!run.value){runs.value=list;setSource(list.find(r=>r.state==='running')||list[0]||null)}
    }catch(e){if(current===generation&&!disposed)issue.value=e.message}
    finally{if(current===generation)checking.value=false}
  },{immediate:true})
  async function create(documentJson) {
    if(locked.value)return
    if(!selected.value){issue.value='请先将当前配置保存到试验库';return}
    const current=generation
    busy.value=true
    try {
      const doc=JSON.parse(documentJson)
      const info=await api('runs',{...post({start:true,profile:selected.value,document:doc}),signal:pending.signal})
      if(current!==generation || disposed)return
      runs.value=[info,...runs.value];setSource(info,doc)
    } catch(e){if(current===generation&&!disposed)issue.value=e.message}
    finally{if(current===generation)busy.value=false}
  }
  const stopping=ref(null)
  async function stop(id) {
    if(!running.value || run.value.id!==id || stopping.value===id)return
    stopping.value=id
    issue.value=''
    const current=generation
    try {
      const info=await api('runs/'+id+'/stop',{...post({}),signal:pending.signal})
      if(disposed || generation!==current || run.value?.id!==id)return
      runs.value=runs.value.map(item=>item.id===id?info:item)
      if(running.value)setSource(info)
    } catch(e) {
      if(!disposed && generation===current && run.value?.id===id)issue.value='停止失败：'+e.message
    } finally {
      if(stopping.value===id)stopping.value=null
    }
  }
  const displayTime = () => Date.now()+clockDelta
  let animation = 0
  function animate() {
    animation = 0
    if (!run.value || !flashes.value.length || disposed) return
    tick.value = displayTime()
    animation = requestAnimationFrame(animate)
  }
  function update() {
    if(!running.value)return
    const now=displayTime()
    tick.value=now
    if(flashes.value.some(f=>now>=f.at+motionMs))
      flashes.value=flashes.value.filter(f=>now<f.at+motionMs)
    if(latest.value && now>=latest.value.at+motionMs)latest.value=null
  }
  const timer=setInterval(update,120)
  let polling=false
  const poll=setInterval(async()=>{
    if(polling||locked.value||!selected.value)return
    polling=true
    const current=generation
    try{
      const list=await api('runs?profile='+encodeURIComponent(selected.value),{signal:pending.signal})
      if(current!==generation||disposed||locked.value)return
      runs.value=list
      const active=list.find(r=>r.state==='running')
      if(active)setSource(active)
    }catch{}finally{polling=false}
  },3000)
  onUnmounted(()=>{disposed=true;generation++;pending?.abort();source?.close();clearInterval(timer);clearInterval(poll);cancelAnimationFrame(animation)})
  const planned=computed(()=>new Map((snapshot.value?.nodes||[]).map(n=>[n.id,n])))
  const configuredId=computed(()=>snapshot.value?.fieldTrial?.observerNodeId??null)
  const localIds=computed(()=>[...reports.value.values()].filter(p=>p.local).map(p=>p.node))
  const observer=computed(()=>{
    return observerId(localIds.value,configuredId.value)
  })
  const localPosition=computed(()=>{
    const fix=run.value?.startGPS, origin=snapshot.value?.fieldTrial?.origin
    if(!origin)return null
    if(lastLocalFix.value)return {...projectFix(lastLocalFix.value,origin,project),motionDirection:lastLocalDirection.value,
      positionSource:gpsLocated(gps.value)?'本机 GPS · 实时定位':'本机 GPS · 最后有效定位'}
    return fix ? {...projectFix(fix,origin,project),positionSource:'本机节点 · 启动时 GPS 定位'} : null
  })
  const observerStatus=computed(()=>{
    const id=observer.value
    if(!id)return localIds.value.length?'日志包含多个本机点号':'等待本机日志识别点号'
    const mismatch=configuredId.value&&id!==configuredId.value
    return '本机 N'+id+(mismatch?'（配置为 N'+configuredId.value+'）':'')
  })
  const nodes=computed(()=>{
    if(!running.value)return locked.value?[]:editor.canvasNodes.value
    return observedNodes(reports.value,observer.value,planned.value,localPosition.value)
  })
  const visuals=computed(()=>{
    if(!running.value)return editor.nodeVisuals.value
    const result=new Map()
    for(const f of flashes.value){
      const progress=(tick.value-f.at)/motionMs
      if(progress<0 || progress>=1)continue
      result.set(f.node,{node_id:f.node,mode:'tx',fillProgress:progress,fieldEmission:progress,fade:1,statusText:summary(f)})
    }
    return [...result.values()]
  })
  const clockUs=computed(()=>run.value?(tick.value-run.value.created)*1000:0)
  return {selected,runs,run,running,locked,tick,latest,reports,observerStatus,issue,status,busy,nodes,visuals,clockUs,create,stop,stopping,setSource}
}

export const FieldStopControl={props:{player:Object},setup(props){
  const player=props.player, dialog=ref(null)
  let target=null
  watch(()=>player.running.value && player.run.value.id,id=>{
    if(id!==target && dialog.value?.open)dialog.value.close()
  })
  function open(){
    target=player.run.value.id
    dialog.value.showModal()
  }
  function confirm(){
    dialog.value.close()
    player.stop(target)
  }
  return ()=>h('div',{class:'field-stop-control'},[
    btn(player.stopping.value?'正在停止…':'停止试验',open,{disabled:!player.running.value || !!player.stopping.value,'aria-haspopup':'dialog'}),
    h('dialog',{ref:dialog,class:'field-trial-dialog field-clear-dialog',role:'alertdialog',
      onKeydown:event=>{
        event.stopPropagation()
        if(event.key==='Escape'){event.preventDefault();dialog.value.close()}
      },
      'aria-labelledby':'field-stop-title','aria-describedby':'field-stop-detail'},[
      h('h2',{id:'field-stop-title'},'停止当前试验？'),
      h('p',{id:'field-stop-detail'},'将停止「'+(player.run.value?.name||'当前试验')+'」的启动脚本，已采集的日志会保留。'),
      h('div',{class:'trial-actions'},[
        btn('取消',()=>dialog.value.close(),{autofocus:true}),
        btn('确认停止',confirm,{class:'btn field-clear-confirm'})
      ])
    ])
  ])
}}

export const MapNotice={props:{player:Object},setup(props){return ()=>{
  const p=props.player;if(!p.running.value)return null
  return h('div',{class:'field-map-notice'},[
    h('time',null,utc(p.tick.value)+' UTC'),
    h('div',{class:'field-observation-status'},[h('span',null,p.observerStatus.value),p.latest.value&&h('strong',null,summary(p.latest.value))])
  ])
}}}
