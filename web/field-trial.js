// Field-only settings travel in the same JSON document as the experiment nodes.
import {l as nodeModelTypes, at as ref, w as computed, T as h, j as component, Z as watch, V as onMounted, z as onUnmounted} from './assets/sceneAssetGeometry-YBcFkxAK.js'

const mapCorner = ref(null)
export const showFieldOrigin = ref(false)
const showNavigation = ref(true)
const emptyTrial = () => ({launchScript: '', ns3Root:'', launchArgs: [], origin: mapCorner.value, originMode:'map', name: '新的试验', adapter: 'raw', runId:'', observerNodeId:null, parameters: [], configFiles: []})
export const fieldTrial = ref(emptyTrial())
const draftKey = 'aquasim_field_experiment_v1'
const revision = ref(0)

function position(value, label) {
  if (!value || !Number.isFinite(value.longitude) || Math.abs(value.longitude) > 180 ||
      !Number.isFinite(value.latitude) || Math.abs(value.latitude) > 90) {
    throw Error(label + '需要有效的经纬度（经度 ±180°，纬度 ±90°）')
  }
  return {longitude: value.longitude, latitude: value.latitude}
}

export function parseTrial(value) {
  if (value === undefined) return emptyTrial()
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw Error('场地试验配置格式错误')
  const {launchScript = '', ns3Root = value.workingDirectory ?? '', launchArgs = [], origin = null} = value
  if (typeof ns3Root !== 'string' || /[\r\n\0]/.test(ns3Root)) throw Error('ns-3 运行根目录应为单行路径')
  if (typeof launchScript !== 'string' || /[\r\n\0]/.test(launchScript)) throw Error('启动脚本应为单行路径')
  if (!Array.isArray(launchArgs) || launchArgs.some(arg => typeof arg !== 'string' || /[\r\n\0]/.test(arg))) {
    throw Error('启动参数应为字符串数组，每项一个参数')
  }
  const {name = '', adapter = 'raw', parameters = [], configFiles = []} = value
  const runId = value.runId ?? ''
  if (typeof runId !== 'string' || (runId && !/^[A-Za-z0-9_-]{1,80}$/.test(runId))) throw Error('场次标识仅支持 1–80 位字母、数字、横线和下划线')
  const observerNodeId=value.observerNodeId??null
  if(observerNodeId!==null && (!Number.isInteger(observerNodeId)||observerNodeId<1||observerNodeId>65535))
    throw Error('本机节点编号应为 1 至 65535 的整数')
  if (typeof name !== 'string' || name.length > 100 || (typeof adapter !== 'string' || !/^[a-z0-9_-]{1,80}$/.test(adapter))) throw Error('名称或适配器无效')
  if (!Array.isArray(parameters) || parameters.some(p => !p || !/^[A-Za-z_][A-Za-z_0-9]*$/.test(p.key) ||
      typeof p.label !== 'string' || typeof p.value !== 'string' || /[\r\n\0]/.test(p.value)) ||
      new Set(parameters.map(p => p.key)).size !== parameters.length) throw Error('参数定义无效或重名')
  if (!Array.isArray(configFiles) || configFiles.some(f => typeof f !== 'string')) throw Error('配置文件列表无效')
  const originMode=value.originMode==='map'||origin===null?'map':'manual'
  return {name:name||'新的试验', originMode, launchScript, ns3Root, launchArgs: [...launchArgs], origin: origin === null ? null : position(origin, '坐标原点'),
    adapter, runId, observerNodeId, parameters, configFiles}
}

export function geoOrigin() {
  const origin = fieldTrial.value.origin
  return origin && {lon: origin.longitude, lat: origin.latitude}
}

export function projectFix(fix, origin, project) {
  const xy = project({lon: fix.longitude, lat: fix.latitude}, {lon: origin.longitude, lat: origin.latitude})
  return {x: Math.round(xy.x * 100) / 100, y: Math.round(xy.y * 100) / 100}
}

export function editLocalPosition(node, change) {
  const moved = ('x' in change && change.x !== node.x) || ('y' in change && change.y !== node.y)
  const result = {...node, ...change}
  if (moved && node.gpsFix) result.gpsFix = {...node.gpsFix, manualXY: true}
  return result
}

// Apply a changed origin to GPS-derived nodes only. Ordinary nodes retain their local XYZ.
export function setFieldOrigin(longitude, latitude, originMode='manual') {
  fieldTrial.value = {...fieldTrial.value, originMode, origin: position({longitude, latitude}, '坐标原点')}
}

export function restoreMapOrigin() {
  fieldTrial.value = {...fieldTrial.value, originMode:'map', origin:mapCorner.value}
}

export function mapOriginFor(bounds) {
  return fieldTrial.value.originMode==='map'?{lon:bounds[0],lat:bounds[1]}:geoOrigin()
}

export function loadedFieldBounds(bounds) {
  mapCorner.value=bounds?{longitude:bounds[0],latitude:bounds[1]}:null
  if(bounds && fieldTrial.value.originMode==='map')setFieldOrigin(bounds[0],bounds[1],'map')
}

export function fieldXY(point, project) {
  const origin=geoOrigin()
  if(!origin||!Number.isFinite(point?.lon)||!Number.isFinite(point?.lat))return 'X — · Y —'
  const {x,y}=project(point,origin)
  return 'X '+Math.round(x)+' m · Y '+Math.round(y)+' m'
}

export function setupFieldFiles(editor, project) {
  let replacing = false
  watch(() => fieldTrial.value.origin, (origin, old) => {
    if (replacing || !origin || (origin.latitude === old?.latitude && origin.longitude === old?.longitude)) return
    editor.editNodes.value = editor.editNodes.value.map(node =>
      node.gpsFix && !node.gpsFix.manualXY ? {...node, ...projectFix(node.gpsFix, origin, project)} : node)
  }, {flush: 'sync'})
  return {
    settings: fieldTrial,
    restore(text, parsed) {
      const doc = JSON.parse(text.replace(/^\uFEFF/, ''))
      parsed.fieldTrial = parseTrial(doc.fieldTrial)
      if(parsed.fieldTrial.originMode==='map'&&mapCorner.value)parsed.fieldTrial.origin=mapCorner.value
      const raw = doc.editor?.nodes ?? doc.nodes
      for (let i = 0; i < parsed.nodes.length; i++) {
        const color = raw[i].modelColor
        if (color !== undefined) {
          if (typeof color !== 'string' || !/^#[0-9a-f]{6}$/i.test(color)) {
            throw Error('节点 ' + parsed.nodes[i].node_id + ' 的模型颜色应为 #RRGGBB')
          }
          parsed.nodes[i].modelColor = color.toLowerCase()
        }
        const rawFix = raw[i].gpsFix
        if (rawFix === undefined) continue
        const fix = position(rawFix, 'GPS 标定点')
        if (typeof rawFix.receivedAt !== 'string' || !Number.isFinite(Date.parse(rawFix.receivedAt))) {
          throw Error('GPS 标定点缺少有效采样时间')
        }
        parsed.nodes[i].gpsFix = {...fix, receivedAt: rawFix.receivedAt}
        if (rawFix.manualXY === true) parsed.nodes[i].gpsFix.manualXY = true
        else if(parsed.fieldTrial.origin) Object.assign(parsed.nodes[i], projectFix(fix, parsed.fieldTrial.origin, project))
      }
    },
    replace(value) {
      revision.value++
      replacing = true
      try { fieldTrial.value = value ?? emptyTrial() } finally { replacing = false }
    },
    draft(documentJson, load, failed) {
      try {
        const saved = localStorage.getItem(draftKey)
        if (saved) load(saved)
      } catch (err) { failed('恢复场地试验草稿失败：' + err.message) }
      watch(documentJson, text => {
        try { localStorage.setItem(draftKey, text) }
        catch { failed('浏览器无法保存草稿，请导出试验配置') }
      })
    }
  }
}

const button = (label, click, attrs = {}) => h('button', {type: 'button', class: 'btn btn-compact', onClick: click, ...attrs}, label)
const input = (label, model, attrs = {}) => h('label', null, [h('span', null, label), h('input', {
  class: 'select', value: model.value, onInput: e => { model.value = e.target.value }, ...attrs})])

export function setupLaunchFields(disabled) {
  const dialog = ref(null), message = ref(''), issue = ref('')
  watch(revision,()=>{message.value='';dialog.value?.close()})
  const params=ref([]), configs=ref('')
  const script = ref(''), args = ref('')
  function open() {
    const trial = fieldTrial.value
    params.value = trial.parameters.map(p=>({...p}))
    configs.value=trial.configFiles.join('\n')
    script.value = trial.launchScript
    args.value = trial.launchArgs.join('\n')
    issue.value = ''
    dialog.value.showModal()
  }
  function apply(event) {
    event.preventDefault()
    try {
      fieldTrial.value = parseTrial({...fieldTrial.value, parameters:params.value.map(p=>({...p})),configFiles:configs.value.split('\n').map(f=>f.trim()).filter(Boolean), launchScript: script.value.trim(),
        launchArgs: args.value === '' ? [] : args.value.replace(/\r\n/g, '\n').split('\n')})
      dialog.value.close()
      message.value = '已应用试验配置'
    } catch (err) { issue.value = err.message }
  }
  return ()=>[
    fieldTrial.value.launchScript
      ? h('div',null,['脚本路径',h('code',null,fieldTrial.value.launchScript)])
      : h('p',{class:'trial-hint'},'尚未设置启动脚本'),
    ...fieldTrial.value.parameters.map((param,i)=>h('label',{key:param.key,class:'field-lib-input'},[param.label,
      h('input',{class:'select',value:param.value,onInput:event=>{
        const trial=fieldTrial.value
        fieldTrial.value={...trial,parameters:trial.parameters.map((p,j)=>j===i?{...p,value:event.target.value}:p)}
      }})])),
    fieldTrial.value.launchArgs.length>0&&h('div',null,['启动参数',h('code',null,fieldTrial.value.launchArgs.join('\n'))]),
    fieldTrial.value.configFiles.length>0&&h('details',null,[h('summary',null,'脚本读取的配置文件'),
      ...fieldTrial.value.configFiles.map(path=>h('code',null,path))]),
    h('div',{class:'trial-actions'},[button('编辑启动配置',open,{disabled:disabled()})]),
    message.value&&h('p',{class:'trial-hint',role:'status'},message.value),
    h('dialog', {ref: dialog, class: 'field-trial-dialog', 'aria-label':'启动脚本与参数'}, [
      h('form', {onSubmit: apply}, [
        h('h2', null, '启动脚本与参数'),
        input('启动脚本路径', script, {placeholder:'例如 ./start-lake.sh'}),
        h('label', null, [h('span', null, '启动参数（每行一个参数）'), h('textarea', {class:'select',rows:4,value:args.value,onInput:e=>{args.value=e.target.value}})]),
        h('details',null,[h('summary',null,'命名参数和配置文件'),
          h('p',{class:'trial-hint'},'启动参数可使用 ${key} 引用下方的值，每行对应一个命令行参数。'),
          ...params.value.map((p,i)=>h('div',{class:'trial-param'},[
            ...[['参数名','key'],['页面标签','label'],['值','value']].map(([label,key])=>h('label',null,[label,
              h('input',{class:'select',value:p[key],onInput:e=>p[key]=e.target.value})])),
            button('移除参数',()=>params.value.splice(i,1))])),
          button('添加参数',()=>params.value.push({key:'',label:'',value:''})),
          h('label',null,['脚本读取的配置文件（每行一个路径）',h('textarea',{class:'select',rows:2,value:configs.value,onInput:e=>configs.value=e.target.value})])]),
        issue.value && h('p', {role:'alert'},issue.value),
        h('div',{class:'trial-actions'},[button('取消',()=>dialog.value.close()),h('button',{class:'btn primary',type:'submit'},'应用配置')])
      ])])
  ]
}

export const FieldTrialPanel = {
  name: 'FieldTrialPanel',
  props: {editor: Object, project: Function, disabled:Boolean},
  setup(props) {
    const longitude = ref(''), latitude = ref(''), originError=ref('')
    watch(()=>fieldTrial.value.origin, origin=>{
      longitude.value=origin?.longitude.toFixed(5)??''
      latitude.value=origin?.latitude.toFixed(5)??''
      originError.value=''
    },{immediate:true})
    function inputCoordinate(text, previous) {
      if(!text.trim())return NaN
      return previous?.toFixed(5)===text.trim()?previous:Number(text)
    }
    function enteredOrigin() {
      const origin=fieldTrial.value.origin
      return {lon:inputCoordinate(longitude.value,origin?.longitude),lat:inputCoordinate(latitude.value,origin?.latitude)}
    }
    function applyOrigin(event) {
      event.preventDefault()
      try {
        if(!longitude.value.trim()||!latitude.value.trim())throw Error('请填写原点经度和纬度')
        const {lon,lat}=enteredOrigin()
        setFieldOrigin(lon,lat)
        originError.value=''
      } catch(err){originError.value=err.message}
    }
    return () => {
      const origin = fieldTrial.value.origin
      const selected = props.editor.selectedEditNode.value?.gpsFix
      return h('section', {class: 'field-trial'}, [
        h('h2', {class:'field-inspector-title'}, '场地试验配置'),
        h('form',{class:'field-settings-block field-origin',onSubmit:applyOrigin,'aria-labelledby':'field-origin-title'},[
          h('div',{class:'field-origin-heading'},[
            h('h3',{id:'field-origin-title'},'坐标原点'),
            button(showFieldOrigin.value?'隐藏原点':'图中标出',()=>{showFieldOrigin.value=!showFieldOrigin.value},{
              disabled:!origin,'aria-pressed':showFieldOrigin.value})
          ]),
          input('经度（°）', longitude, {inputmode:'decimal',required:true,disabled:props.disabled}),
          input('纬度（°）', latitude, {inputmode:'decimal',required:true,disabled:props.disabled}),
          h('small',{class:'field-xy'},fieldXY(enteredOrigin(),props.project)),
          (fieldTrial.value.originMode==='manual'||!origin)&&h('span',{class:'trial-hint'},fieldTrial.value.originMode==='manual'?'来源为手动设置':'等待底图范围'),
          !props.disabled&&h('div',{class:'trial-actions'},[h('button',{type:'submit',class:'btn btn-compact'},'应用原点'),
            button('使用底图左下角',()=>setFieldOrigin(mapCorner.value.longitude,mapCorner.value.latitude,'map'),{disabled:!mapCorner.value})]),
          originError.value&&h('p',{role:'alert'},originError.value)
        ]),
        !props.disabled && selected && h('section',{class:'field-settings-block'},[
          h('h3',null,'所选节点的 GPS 标定'),
          h('p',{class:'trial-summary'},[`${selected.longitude.toFixed(5)},${selected.latitude.toFixed(5)}`,
            h('small',{class:'field-xy'},fieldXY({lon:selected.longitude,lat:selected.latitude},props.project))]),
          h('small',{class:'trial-hint'},'接收时间　'+selected.receivedAt)
        ]),
      ])
    }
  }
}

// The field server is commonly opened over LAN HTTP, where navigator.clipboard can be unavailable.
function copyWithSelection(text) {
  const previous = document.activeElement
  const input = document.createElement('textarea')
  input.className = 'field-copy-selection'
  input.value = text
  input.readOnly = true
  document.body.append(input)
  try {
    input.select()
    return document.execCommand('copy')
  } finally {
    input.remove()
    previous?.focus({preventScroll:true})
  }
}

export const FieldCoordinate = {
  props: {position:Object, xy:Object, project:Function, rows:Boolean},
  setup(props) {
    const feedback = ref('')
    let timer
    onUnmounted(() => clearTimeout(timer))
    async function copy(text) {
      let ok = false
      try {
        await navigator.clipboard.writeText(text)
        ok = true
      } catch {
        try { ok = copyWithSelection(text) } catch {}
      }
      feedback.value = ok ? '已复制' : '请选中坐标手动复制'
      clearTimeout(timer)
      timer = setTimeout(() => { feedback.value = '' }, 1800)
    }
    return () => {
      const {lon, lat} = props.position || {}
      const geo = Number.isFinite(lon) && Number.isFinite(lat) ? lon.toFixed(5)+','+lat.toFixed(5) : ''
      const origin=geoOrigin()
      const local=props.xy ?? (geo && origin && props.project(props.position,origin))
      const xy=Number.isFinite(local?.x) && Number.isFinite(local?.y) ? Math.round(local.x)+','+Math.round(local.y) : ''
      if(props.rows){
        const row=(name,value,label)=>h('button',{type:'button',class:'temp-coordinate-row',disabled:!value,
          'aria-label':'复制'+label+' '+value,title:'点击复制'+label,onClick:()=>copy(value)},[
          h('span',{class:'temp-coordinate-label'},name),h('span',{class:'temp-coordinate-value'},value||'—'),
          h('svg',{viewBox:'0 0 16 16',width:14,height:14,'aria-hidden':'true',fill:'none',stroke:'currentColor','stroke-width':1.3},[
            h('rect',{x:5.5,y:5.5,width:8,height:8,rx:1.5}),h('path',{d:'M10 4V3A1.5 1.5 0 0 0 8.5 1.5H3A1.5 1.5 0 0 0 1.5 3v5.5A1.5 1.5 0 0 0 3 10h1'})])])
        return h('div',{class:'temp-coordinate-list'},[row('经纬度',geo,'经纬度'),row('XY（米）',xy,' XY'),
          h('small',{class:'temp-copy-status',role:'status'},feedback.value)])
      }
      return h('span', {class:'field-coordinate'}, [
        h('button', {type:'button', disabled:!geo,
          title:'复制经纬度（经度,纬度）','aria-label':'复制经纬度 '+geo,onClick:()=>copy(geo)}, geo || '经纬度 —'),
        h('button',{type:'button',class:'field-xy field-copy-xy',title:'复制 XY（米）','aria-label':'复制 XY '+xy,
            disabled:!xy,onClick:()=>copy(xy)},xy?'XY · '+xy+' m':'XY —'),
        h('span', {role:'status'}, feedback.value)
      ])
    }
  }
}

export const FieldPointType = {
  props: {point: Object},
  setup(props) {
    return () => h('label', {class:'field-point-type'}, [
      h('span', null, '点位类型'),
      h('select', {class:'select', value:props.point.modelType,
        onChange:event=>{props.point.modelType=event.target.value}},
        nodeModelTypes.map(({value,label})=>h('option',{key:value,value},label)))
    ])
  }
}

// Change the painted body material while retaining the windows, frame and indicator.
export const bodyMaterial = {auv:'yellow', rov:'yellow', vessel:'white', buoy:'orange', sensor:'metal'}

export function fieldModelPalette(palette, type, color) {
  const material = bodyMaterial[type]
  if (!color || !material || color === palette[material]) return palette
  function shade(target, amount) {
    return '#' + [1, 3, 5].map(offset => {
      const channel = parseInt(color.slice(offset, offset + 2), 16)
      return Math.round(channel + (target - channel) * amount).toString(16).padStart(2, '0')
    }).join('')
  }
  return {...palette, [material]:color, [material + 'Light']:shade(255, 0.32), [material + 'Dark']:shade(0, 0.38)}
}

const colors = [['天蓝','#38bdf8'],['绿色','#22c55e'],['黄色','#facc15'],['橙色','#fb923c'],['红色','#ef4444'],['紫色','#a78bfa'],['白色','#ffffff'],['黑色','#171717']]

export const FieldColorPalette = {
  props:{label:String,color:String,defaultColor:String,disabled:Boolean},
  emits:['change'],
  setup(props,{emit}) {
    return ()=>h('fieldset',{class:'field-color-palette',disabled:props.disabled},[
      h('legend',null,props.label),
      ...colors.map(([name,color])=>h('button',{type:'button',title:name,'aria-label':props.label+' · '+name,
        'aria-pressed':(props.color??props.defaultColor)===color,style:{'--swatch':color},onClick:()=>emit('change',color)})),
      h('label',{title:'自定义颜色'},['自定义',h('input',{type:'color','aria-label':props.label+' · 自定义',value:props.color??props.defaultColor,
        onChange:event=>emit('change',event.target.value)})]),
      h('button',{type:'button',class:'btn btn-compact',disabled:!props.color||props.color===props.defaultColor,onClick:()=>emit('change',undefined)},'恢复默认色')
    ])
  }
}
export const FieldModelColor={
  props:{color:String,defaultColor:String,disabled:Boolean},emits:['change'],
  setup(props,{emit}){return ()=>component(FieldColorPalette,{...props,label:'模型颜色',onChange:color=>emit('change',color)})}
}

// Both the map and the calibration button consume the existing hardware status poll.
export function useFieldGPS() {
  const latest = ref(null)
  const status = event => { latest.value = event.detail?.gps ?? null }
  const offline = () => { latest.value = null }
  onMounted(() => {
    document.addEventListener('aquasim:field-status', status)
    document.addEventListener('aquasim:field-error', offline)
  })
  onUnmounted(() => {
    document.removeEventListener('aquasim:field-status', status)
    document.removeEventListener('aquasim:field-error', offline)
  })
  return latest
}

export function gpsLocated(gps) {
  return gps?.connected && gps.fixValid && !gps.stale && !gps.error &&
    Number.isFinite(gps.latitude) && Number.isFinite(gps.longitude)
}

export function gpsBearing(gps) {
  if (!gpsLocated(gps)) return null
  if (Number.isFinite(gps.trueHeading)) return gps.trueHeading
  return Number.isFinite(gps.courseOverGround) ? gps.courseOverGround : null
}

export const FieldCalibration={
  props:{project:Function,placeMarker:Function,disabled:Boolean},
  emits:['locate'],
  setup(props,{emit}){
    const latest=useFieldGPS()
    const dialog=ref(null), longitude=ref(''), latitude=ref(''), east=ref(''), north=ref(''), mode=ref('geo'), issue=ref('')
    function openMarkerForm() {
      longitude.value=''; latitude.value=''; east.value=''; north.value=''; issue.value=''
      dialog.value.showModal()
    }
    function createMarker(event) {
      event.preventDefault()
      try {
        if(mode.value==='xy') {
          if(!east.value.trim()||!north.value.trim())throw Error('请填写 X 和 Y')
          props.placeMarker({x:Number(east.value),y:Number(north.value)})
        } else {
        if (!longitude.value.trim() || !latitude.value.trim()) throw Error('请填写经度和纬度')
        const point=position({longitude:Number(longitude.value),latitude:Number(latitude.value)},'临时标点')
        props.placeMarker({lon:point.longitude,lat:point.latitude})
        }
        dialog.value.close()
      } catch (err) { issue.value=err.message }
    }
    function unavailable() {
      const gps = latest.value
      if (!gps?.connected) return '请先连接 GPS'
      if (!gpsLocated(gps)) return '等待有效 GPS 定位'
      if (!fieldTrial.value.origin) return '请先设置试验坐标原点'
      return ''
    }
    function locate() {
      if (props.disabled || unavailable()) return
      showNavigation.value=true
      emit('locate', projectFix(latest.value, fieldTrial.value.origin, props.project))
    }
    return ()=>h('div',{class:'field-calibration'},[
      h('button',{type:'button',class:'toolbar-btn',disabled:!!unavailable()||props.disabled,
        'aria-label':'标定当前位置',title:unavailable()||'居中显示本机 GPS 坐标',onClick:locate},[
        h('svg',{viewBox:'0 0 24 24',width:20,height:20,fill:'none',stroke:'currentColor','stroke-width':1.8,'aria-hidden':'true'},[
          h('circle',{cx:12,cy:12,r:7}),h('circle',{cx:12,cy:12,r:2}),h('path',{d:'M12 2v4m0 12v4M2 12h4m12 0h4'})])]),
      h('button',{type:'button',class:'toolbar-btn','aria-label':'显示导航图标','aria-pressed':showNavigation.value,
        title:showNavigation.value?'隐藏导航图标':'显示导航图标',onClick:()=>{showNavigation.value=!showNavigation.value}},[
        h('svg',{viewBox:'0 0 24 24',width:20,height:20,'aria-hidden':'true',stroke:'currentColor','stroke-width':1.8,'stroke-linejoin':'round'},[
          h('path',{d:'M20 4 14 20 11 13 4 10 Z',fill:showNavigation.value?'currentColor':'none'}),
          !showNavigation.value&&h('path',{d:'M3 3 21 21','stroke-linecap':'round'})
        ])]),
      h('button',{type:'button',class:'toolbar-btn',disabled:props.disabled,'aria-haspopup':'dialog',
        title:'输入经纬度创建临时标点','aria-label':'输入经纬度创建临时标点',onClick:openMarkerForm},[
        h('svg',{viewBox:'0 0 24 24',width:20,height:20,fill:'none',stroke:'currentColor','stroke-width':1.8,'aria-hidden':'true'},[
          h('path',{d:'M18 10c0 4.5-6 10-6 10s-6-5.5-6-10a6 6 0 1 1 12 0Z'}),
          h('path',{d:'M12 7v6m-3-3h6'})])]),
      h('dialog',{ref:dialog,class:'field-trial-dialog','aria-label':'经纬度标点',
        onKeydown:event=>event.stopPropagation()},[
        h('form',{onSubmit:createMarker},[
          h('h2',null,'临时标点'),
          h('div',{class:'trial-actions'},[['geo','经纬度标点'],['xy','XY 标点']].map(([key,label])=>
            button(label,()=>{mode.value=key;issue.value=''}, {'aria-pressed':mode.value===key}))),
          mode.value==='xy' ? [
            input('X 东（米）',east,{type:'number',step:'any',required:true}),
            input('Y 北（米）',north,{type:'number',step:'any',required:true})
          ] : [
          input('经度（°）',longitude,{type:'number',min:-180,max:180,step:'any',required:true,autofocus:true}),
          input('纬度（°）',latitude,{type:'number',min:-90,max:90,step:'any',required:true})],
          issue.value && h('p',{role:'alert'},issue.value),
          h('div',{class:'trial-actions'},[button('取消',()=>dialog.value.close()),
            h('button',{type:'submit',class:'btn primary'},'创建临时标点')])
        ])])
    ])
  }
}

// A dismissal owns the whole pointer gesture, including the click emitted after pointerup.
export function dismissFieldDetailsOnOutsidePress(getPanel, close) {
  let gesture = null
  function consume(event) {
    event.preventDefault()
    event.stopImmediatePropagation()
  }
  function down(event) {
    if (!event.isPrimary) return
    gesture = null
    const panel = getPanel()
    if (!panel || !panel.getClientRects().length || event.composedPath().includes(panel) ||
        event.target.closest?.('.field-calibration') ||
        ((event.button===2 || event.ctrlKey) && event.target.closest?.('.field-map-marker'))) return
    gesture = event.pointerId
    consume(event)
    close()
  }
  function finish(event) {
    if (gesture === null || (event.pointerId != null && event.pointerId !== gesture)) return
    if (event.type === 'pointercancel') {
      gesture = null
      return
    }
    if (event.type === 'click' && event.detail === 0) return
    consume(event)
    if (event.type === 'click' || event.type === 'auxclick') gesture = null
  }
  const events = ['pointerup', 'pointercancel', 'click', 'auxclick', 'contextmenu']
  onMounted(() => {
    window.addEventListener('pointerdown', down, true)
    for (const event of events) window.addEventListener(event, finish, true)
  })
  onUnmounted(() => {
    window.removeEventListener('pointerdown', down, true)
    for (const event of events) window.removeEventListener(event, finish, true)
  })
}

export const FieldMapMarkers = {
  props:{marker:Object, selected:String, cursor:Object, screen:Function, project:Function, width:Number, height:Number,
    editable:Boolean,canConvert:Boolean},
  emits:['select','remove','convert'],
  setup(props,{emit}) {
    const latest = useFieldGPS()
    watch(()=>showNavigation.value && !!gpsLocated(latest.value),visible=>{
      if(!visible && props.selected==='gps')emit('select',null)
    })
    function coordinateCard(title,position,xy,x,y,actions) {
      const height=actions?180:135
      return h('section',{class:'field-marker-card',role:'group','aria-label':title+'详情',
        style:{left:Math.max(4,x+258<=props.width?x+12:x-252)+'px',top:Math.max(4,y+height+5<=props.height?y+12:y-height)+'px'}},[
        h('header',null,[h('strong',null,title),h('button',{type:'button',title:'关闭','aria-label':'关闭'+title+'详情',onClick:()=>emit('select',null)},'×')]),
        component(FieldCoordinate,{position,xy,project:props.project,rows:true}),
        actions
      ])
    }
    function navigationIcon() {
      const gps = latest.value, origin = fieldTrial.value.origin
      if (!showNavigation.value || !gpsLocated(gps) || !origin) return null
      const xy = projectFix(gps, origin, props.project)
      const {x,y} = props.screen(xy.x,xy.y)
      if (!(x >= 0 && x <= props.width && y >= 0 && y <= props.height)) return null
      const cursor=props.cursor
      const hovered=cursor && Math.hypot(cursor.x-x,cursor.y-y)<=16
      const heading = Number.isFinite(gps.trueHeading)
      const angle = gpsBearing(gps)
      const directed = Number.isFinite(angle)
      const label = directed ? (heading ? '船艏向 ' : '对地航向 ') + (Math.round(angle) % 360) + '°' : '方向未知'
      return [h('div',{class:'field-gps-location',style:{left:x+'px',top:y+'px'},
        role:'img','aria-label':'本机 GPS · '+label},[
        h('svg',{viewBox:'0 0 32 32','aria-hidden':'true'},[
          h('circle',{cx:16,cy:16,r:15,fill:'#0071e3','fill-opacity':0.16}),
          directed
            ? h('path',{d:'M16 3 L26 26 L16 21 L6 26 Z',transform:'rotate('+angle+' 16 16)',
                fill:'#087be7',stroke:'white','stroke-width':2,'stroke-linejoin':'round'})
            : h('circle',{cx:16,cy:16,r:6.5,fill:'#087be7',stroke:'white','stroke-width':2.5})
        ]),
        h('span',{hidden:directed && !hovered},directed ? label : '本机 GPS')
      ]), props.selected==='gps' && coordinateCard('本机 GPS',{lon:gps.longitude,lat:gps.latitude},xy,x,y)]
    }
    function originIcon() {
      if (!showFieldOrigin.value || !geoOrigin()) return null
      const {x,y} = props.screen(0,0)
      return h('svg',{class:'field-map-origin',style:{left:x+'px',top:y+'px'},viewBox:'0 0 26 28',
        role:'img','aria-label':'坐标原点'},[
        h('title',null,'坐标原点 · 0,0'),
        h('path',{d:'M4 24V3l8-1 10 3-5 5 5 4-10-2-8 1',fill:'#7941bb',stroke:'white','stroke-width':1.8,'stroke-linejoin':'round'}),
        h('circle',{cx:4,cy:24,r:2.8,fill:'#7941bb',stroke:'white','stroke-width':1.6})
      ])
    }
    function markerDetails() {
      const point=props.marker
      if (!point) return null
      const origin=geoOrigin()
      const xy=point.position&&origin?props.project(point.position,origin):point.xy
      const {x,y}=props.screen(xy.x,xy.y)
      if (!(x>=0 && y>=0 && x<=props.width && y<=props.height)) return null
      return [
        h('button',{type:'button',class:'field-map-marker',style:{left:x+'px',top:y+'px'},
          title:'临时标点','aria-label':'临时标点','aria-pressed':props.selected==='marker',onClick:()=>emit('select','marker'),
          onContextmenu:event=>{event.preventDefault();event.stopPropagation();emit('select','marker')}}),
        props.selected==='marker'&&coordinateCard('标记',point.position,xy,x,y,
          h('div',{class:'trial-actions'},[
            props.editable && h('button',{type:'button',class:'btn btn-compact',disabled:!props.canConvert,
              title:props.canConvert?'在此位置创建普通节点':'节点数已达上限',
              onClick:()=>emit('convert',xy)},'转为普通节点'),
            h('button',{type:'button',class:'btn btn-compact',disabled:!Number.isFinite(point.position?.lon)||!Number.isFinite(point.position?.lat),
              onClick:()=>setFieldOrigin(point.position.lon,point.position.lat)},'设为坐标原点'),
            h('button',{type:'button',class:'btn btn-compact field-marker-remove',onClick:()=>emit('remove')},'移除')
          ]))
      ]
    }
    return ()=>h('div',{class:'field-map-markers'},[originIcon(),navigationIcon(),markerDetails()])
  }
}

export const FieldClearDialog = {
  props:{hasPoints:Boolean,hasLines:Boolean},
  emits:['confirm','close'],
  setup(props,{emit}) {
    const dialog=ref(null), scope=ref('all')
    onMounted(()=>dialog.value.showModal())
    function option(value,label,disabled=false) {
      return h('label',null,[
        h('input',{type:'radio',name:'field-clear-scope',value,checked:scope.value===value,
          disabled,onChange:()=>{scope.value=value}}),label
      ])
    }
    function close() {
      dialog.value.close()
      emit('close')
    }
    function confirm(event) {
      event.preventDefault()
      emit('confirm',scope.value)
      close()
    }
    return ()=>h('dialog',{ref:dialog,class:'field-trial-dialog field-clear-dialog',role:'alertdialog',
      'aria-labelledby':'field-clear-title',onCancel:event=>{event.preventDefault();close()},
      onKeydown:event=>event.stopPropagation()},[
      h('form',{onSubmit:confirm},[
        h('h2',{id:'field-clear-title'},[h('span',{class:'field-warning-icon','aria-hidden':'true'},'!'),'清除地图对象']),
        h('fieldset',null,[
          h('legend',null,'清除范围'),
          option('all','清除所有节点和连线'),
          option('points','仅清除点',!props.hasPoints),
          option('lines','仅清除线',!props.hasLines)
        ]),
        scope.value!=='lines'&&props.hasPoints&&h('p',null,'清除点时，地图标记和锚定到这些节点的连线也会移除。'),
        h('div',{class:'trial-actions'},[
          h('button',{type:'button',class:'btn',autofocus:true,onClick:close},'取消'),
          h('button',{type:'submit',class:'btn field-clear-confirm'},'确认清除')
        ])
      ])
    ])
  }
}

export const FieldDeleteLayer = {
  props:{pick:Function},
  emits:['remove','exit','pan'],
  setup(props,{emit}) {
    const layer=ref(null)
    let page
    function exitOnContextMenu(event) {
      event.preventDefault()
      event.stopPropagation()
      clear()
      emit('exit')
    }
    onMounted(()=>{
      page=layer.value.closest('.field-page')
      page?.addEventListener('contextmenu',exitOnContextMenu,true)
    })
    onUnmounted(()=>page?.removeEventListener('contextmenu',exitOnContextMenu,true))
    const pointer=ref(null)
    const hover=computed(()=>pointer.value?props.pick(pointer.value.x,pointer.value.y):null)
    let press=null
    function move(event) {
      const rect=event.currentTarget.getBoundingClientRect()
      pointer.value={x:event.clientX-rect.left,y:event.clientY-rect.top}
      if(press && Math.hypot(event.clientX-press.x,event.clientY-press.y)>4)press=null
    }
    function down(event) {
      press=null
      if(!event.isPrimary)return
      if(event.button===1){
        event.preventDefault()
        clear()
        emit('pan',event)
        return
      }
      if(event.button!==0)return
      move(event)
      if(hover.value)press={item:hover.value,x:event.clientX,y:event.clientY}
    }
    function up(event) {
      move(event)
      const item=hover.value
      if(event.isPrimary && event.button===0 && press && item && item.kind===press.item.kind && item.id===press.item.id){
        emit('remove',item)
        pointer.value=null
      }
      press=null
    }
    function clear(){press=null;pointer.value=null}
    return ()=>{
      const item=hover.value
      return h('div',{ref:layer,class:'field-delete-layer',onPointermove:move,onPointerdown:down,onPointerup:up,
        onPointerleave:clear,onPointercancel:clear},[
        item&&h('svg',{class:'field-delete-highlight','aria-hidden':'true'},[
          item.kind==='line'?h('line',{x1:item.start.x,y1:item.start.y,x2:item.end.x,y2:item.end.y}):
            h('circle',{cx:item.x,cy:item.y,r:item.radius})]),
        h('span',{class:'field-delete-hint'},[item?'点击删除'+item.name:'点击要删除的对象',' · 右键或',h('kbd',null,'Esc'),'退出'])
      ])
    }
  }
}

export function useNavigationPosition(project) {
  const gps=useFieldGPS()
  return computed(()=>showNavigation.value && gpsLocated(gps.value) && fieldTrial.value.origin
    ? projectFix(gps.value,fieldTrial.value.origin,project) : null)
}

export const FieldNodeGeoEditor = {
  props:{node:Object, disabled:Boolean, unproject:Function, project:Function, valid:Function},
  emits:['move'],
  setup(props,{emit}) {
    const lon=ref(''), lat=ref(''), error=ref('')
    watch(()=>[props.node.node_id,props.node.x,props.node.y,geoOrigin()?.lon,geoOrigin()?.lat],()=>{
      const origin=geoOrigin(), at=origin && props.unproject(props.node,origin)
      lon.value=at?.lon.toFixed(7)??'';lat.value=at?.lat.toFixed(7)??'';error.value=''
    },{immediate:true})
    function apply(event) {
      event.preventDefault()
      const origin=geoOrigin(), point={lon:Number(lon.value),lat:Number(lat.value)}
      if(!origin || props.disabled)return
      if(!lon.value.trim()||!lat.value.trim()||!props.valid(point,origin)){
        error.value='经纬度超出当前原点的投影范围';return
      }
      const xy=props.project(point,origin)
      emit('move',{node_id:props.node.node_id,...xy})
      error.value=''
    }
    return ()=>h('form',{class:'field-geo-editor',onSubmit:apply},[
      input('经度（°）',lon,{type:'number',min:-180,max:180,step:'any',required:true,disabled:props.disabled||!geoOrigin()}),
      input('纬度（°）',lat,{type:'number',min:-90,max:90,step:'any',required:true,disabled:props.disabled||!geoOrigin()}),
      h('button',{class:'btn btn-compact',type:'submit',disabled:props.disabled||!geoOrigin()},'应用经纬度'),
      !geoOrigin()&&h('small',null,'请先设置坐标原点'),error.value&&h('small',{role:'alert'},error.value)
    ])
  }
}
