import {at as ref,w as computed,T as h,j as component,R as nextTick,V as onMounted,z as onUnmounted} from '../assets/sceneAssetGeometry-YBcFkxAK.js'
import {icon,tool,useWindowLayout} from './layout.js'
import FieldSelect from '../field-select.js'
import {ports,stream,hex,wirePayload} from './transport.js'
import {defaults,sourceLimit,runner,lineAssembler} from './scripts.js'

const storageKey='aquasim.serial-debug.v1'
const button=(label,fn,attrs={})=>h('button',{type:'button',class:'btn btn-compact',onClick:fn,...attrs},label)
const check=(label,value,change,disabled=false)=>h('label',{class:'sd-check'},[h('input',{type:'checkbox',checked:value,disabled,onChange:e=>change(e.target.checked)}),label])
const field=(label,control)=>h('label',{class:'sd-field'},[h('span',null,label),control])
const select=(label,value,options,change,attrs={})=>component(FieldSelect,{label,modelValue:value,options,'onUpdate:modelValue':change,...attrs})
const input=(value,change,attrs={})=>h('input',{class:'select',value,onInput:e=>change(e.target.value),...attrs})
const area=(value,change,attrs={})=>h('textarea',{value,onInput:e=>change(e.target.value),spellcheck:false,...attrs})
const modes=['文本','HEX'],encodings=['utf-8','ascii','gb18030','big5','utf-16le','shift_jis'],endings=['无','CR','LF','CRLF']
const defaultPort={port:'',baudRate:115200,dataBits:8,stopBits:1,parity:'none'}
const examples={
  rx:[{name:'原样输出',source:defaults.rx},{name:'逗号分列',source:'function process(text) {\n    return text.split(",").map(s => s.trim()).join(" | ");\n}'}],
  tx:[{name:'文本发送',source:defaults.tx},{name:'递增序号',source:'let sequence = 0;\nfunction generate(input) {\n    return (input || "PING") + "," + (++sequence);\n}'}]
}
function download(name,text){
  const url=URL.createObjectURL(new Blob([text],{type:'text/plain;charset=utf-8'}))
  const a=document.createElement('a');a.href=url;a.download=name;a.click()
  setTimeout(()=>URL.revokeObjectURL(url),1000)
}
// Decode serial reads as a stream; only device line endings finish an RX text row.
function textRows(entries,preprocess){
  const rows=[]
  let open=null,lastCR=false,segment
  for(const entry of entries){
    if(entry.dir!=='RX'){
      rows.push(entry)
      continue
    }
    if(segment!==entry.segment){
      open=null
      lastCR=false
      segment=entry.segment
    }
    if(preprocess&&entry.processed!==undefined){
      open=null
      lastCR=false
      if(entry.processed){
        for(const text of entry.processed.split(/\r\n|\r|\n/))rows.push({dir:'RX',time:entry.time,text})
      }
      continue
    }
    let text=entry.text
    if(!text)continue
    if(lastCR&&text.startsWith('\n'))text=text.slice(1)
    lastCR=text.endsWith('\r')
    const parts=text.split(/\r\n|\r|\n/)
    for(let i=0;i<parts.length;i++){
      const finished=i<parts.length-1
      if(!finished&&!parts[i])break
      if(!open){
        open={dir:'RX',time:entry.time,text:''}
        rows.push(open)
      }
      open.text+=parts[i]
      if(finished)open=null
    }
  }
  return rows
}
const logClock=new Intl.DateTimeFormat('zh-CN',{hour12:false,fractionalSecondDigits:3,hour:'2-digit',minute:'2-digit',second:'2-digit'})

export default {
  emits:['close'],
  setup(props,{emit,expose}){
    let saved={}
    try{saved=JSON.parse(localStorage.getItem(storageKey))||{}}catch{}
    const win=useWindowLayout(),preferences=ref(null),wrap=ref(saved.wrap??true),fontSize=ref(saved.fontSize||13)
    const config=ref({...defaultPort,...saved.config}), devices=ref([]), state=ref('未连接'), notice=ref('')
    const mode=ref('文本'),sendMode=ref('文本'),encoding=ref(saved.encoding||'utf-8'),ending=ref(saved.ending||'CRLF')
    const draft=ref(saved.draft||''),presets=ref(saved.presets||[])
    const sendPanel=ref('send'),presetDraft=ref(null),editIndex=ref(-1),repeatPreset=ref(null)
    const interval=ref(1000),repeating=ref(false),sending=ref(false),rxCount=ref(0),txCount=ref(0)
    const paused=ref(false),scroll=ref(true),timestamp=ref(true),directions=ref({RX:true,TX:true,SYS:true}),filter=ref('')
    const consoleEl=ref(null),revision=ref(0)
    const libraries=ref(saved.libraries||examples),selected=ref(saved.selected||{rx:'原样输出',tx:'文本发送'})
    const sources=ref(saved.sources||{...defaults}),enabled=ref({rx:false,tx:false})
    const editing=ref(''),editName=ref(''),editSource=ref(''),sample=ref(''),preview=ref(''),scriptError=ref(''),picker=ref(null),scriptDialog=ref(null)
    const page=new AbortController()
    let connection,write,rxRunner,txRunner,previewRunner,repeatToken=0,scriptGeneration=0
    let decoder=new TextDecoder(encoding.value),lines=lineAssembler(),entries=[],logSize=0,rxSegment=0,frame,timer
    function persist(){
      try{localStorage.setItem(storageKey,JSON.stringify({wrap:wrap.value,fontSize:fontSize.value,config:config.value,encoding:encoding.value,ending:ending.value,
        draft:draft.value,presets:presets.value,libraries:libraries.value,selected:selected.value,sources:sources.value}))}catch{notice.value='浏览器无法保存调试偏好'}
    }
    function redraw(){
      if(paused.value||frame)return
      frame=requestAnimationFrame(()=>{frame=0;revision.value++
        if(scroll.value)nextTick(()=>{if(consoleEl.value)consoleEl.value.scrollTop=consoleEl.value.scrollHeight})})
    }
    function append(dir,text,bytes,processed){
      const size=(text.length+(processed?.length||0))*2+(bytes?.length||0)+80
      entries.push({dir,text,bytes,processed,size,segment:rxSegment,time:logClock.format(Date.now())})
      logSize+=size
      while(entries.length>1500||logSize>1048576)logSize-=entries.shift().size
      redraw()
    }
    const display=computed(()=>{
      void revision.value
      const rows=[]
      const binary=mode.value==='HEX'
      const search=filter.value.toLowerCase()
      for(const e of binary?entries:textRows(entries,enabled.value.rx)){
        if(!directions.value[e.dir])continue
        const text=binary&&e.bytes?hex(e.bytes):e.text
        if(!text.toLowerCase().includes(search))continue
        rows.push((timestamp.value?e.time+'  ':'')+e.dir+'  '+text.replace(/\r?\n$/,''))
      }
      return rows.join('\n')
    })
    async function refresh(){try{devices.value=await ports(page.signal)}catch(e){if(!page.signal.aborted)notice.value=e.message}}
    function stopRepeat(){
      repeatToken++;clearTimeout(timer);repeating.value=false;repeatPreset.value=null
      txRunner?.close();txRunner=null
    }
    function resetRx(){rxSegment++;rxRunner?.close();rxRunner=null;lines=lineAssembler()}
    function disconnect(){
      connection?.abort();connection=null;write=null
      stopRepeat();resetRx();state.value='未连接'
    }
    function report(e){notice.value=e.message||String(e);append('SYS',notice.value)}
    async function receive(bytes,owner){
      const text=decoder.decode(bytes,{stream:true})
      rxCount.value+=bytes.length
      let transformed
      if(enabled.value.rx){
        let vm
        try{
          const batch=lines(text)
          transformed=''
          if(batch.length){
            vm=rxRunner??=runner('rx',sources.value.rx)
            const output=await vm.run(batch)
            if(vm===rxRunner)transformed=output.filter(Boolean).join('\n')
          }
        }catch(e){
          if(connection!==owner)return
          if(enabled.value.rx&&(!vm||vm===rxRunner)){report(e);enabled.value.rx=false;resetRx()}
          transformed=undefined
        }
      }
      if(connection===owner)append('RX',text,bytes,transformed)
    }
    async function connect(){
      if(connection){disconnect();append('SYS','已断开');return}
      if(!config.value.port){notice.value='请选择或输入 N100 串口';return}
      const owner=new AbortController()
      connection=owner;state.value='连接中';notice.value='';persist()
      decoder=new TextDecoder(encoding.value);resetRx()
      try{
        await stream(config.value,owner.signal,send=>{
          if(connection!==owner)return
          write=send;state.value='已连接';append('SYS','已连接 '+config.value.port)
        },bytes=>receive(bytes,owner))
      }catch(e){if(!owner.signal.aborted)report(e)}
      finally{if(connection===owner)disconnect()}
    }
    function command(){return {text:draft.value,mode:sendMode.value,encoding:encoding.value,ending:ending.value,
      script:enabled.value.tx?sources.value.tx:null}}
    async function transmit(cmd,token){
      if(!write||sending.value)return
      const owner=connection
      sending.value=true
      try{
        let value=cmd.text
        if(cmd.script!==null){
          const vm=txRunner??=runner('tx',cmd.script)
          const outputs=await vm.run([value])
          value=outputs[0]
          if(value===null)return
        }
        const packet=wirePayload(value,cmd.script!==null?'文本':cmd.mode,cmd.ending,cmd.encoding)
        if(owner!==connection||token!==repeatToken)return
        const bytes=await write(packet)
        if(owner!==connection)return
        txCount.value+=bytes.length
        append('TX',new TextDecoder(cmd.encoding).decode(bytes),bytes)
      }catch(e){if(owner===connection&&token===repeatToken){stopRepeat();report(e)}}
      finally{sending.value=false}
    }
    function startRepeat(cmd,index=null){
      if(repeating.value){stopRepeat();return}
      const delay=Number(interval.value)
      if(!Number.isInteger(delay)||delay<10||delay>3600000){report(Error('发送间隔应为 10–3600000 ms'));return}
      stopRepeat()
      const token=repeatToken
      repeatPreset.value=index
      repeating.value=true
      async function tick(){
        await transmit(cmd,token)
        if(repeating.value&&token===repeatToken)timer=setTimeout(tick,delay)
      }
      tick()
    }
    function selectScript(kind,name){
      const entry=libraries.value[kind].find(s=>s.name===name)
      if(!entry)return
      selected.value[kind]=name;sources.value[kind]=entry.source
      if(kind==='rx')resetRx();else stopRepeat()
      persist()
    }
    let scriptBaseline
    function saveScript(){
      const kind=editing.value,name=editName.value.trim(),source=editSource.value
      if(!name||new TextEncoder().encode(source).length>sourceLimit(kind)){scriptError.value='请检查脚本名称和长度';return false}
      libraries.value[kind]=[...libraries.value[kind].filter(s=>s.name!==name),{name,source}]
      scriptBaseline={name,source};editName.value=name;scriptError.value=''
      persist()
      return true
    }
    function openScript(kind){
      editing.value=kind
      loadScript({name:selected.value[kind],source:sources.value[kind]},true)
      sample.value=kind==='rx'?'A,1\nB,2':'PING';preview.value='';scriptError.value=''
      scriptDialog.value.showModal()
    }
    function invalidatePreview(){
      scriptGeneration++;previewRunner?.close();previewRunner=null;preview.value='';scriptError.value=''
    }
    function closeScript(){invalidatePreview();scriptDialog.value.close()}
    function loadScript(row,opening=false){
      if(!opening&&scriptBaseline&&(scriptBaseline.name!==editName.value||scriptBaseline.source!==editSource.value)
        &&!window.confirm('放弃当前脚本的未保存修改？'))return
      invalidatePreview()
      scriptBaseline={name:row.name,source:row.source}
      editName.value=row.name;editSource.value=row.source
    }
    async function scriptAction(apply){
      const gen=++scriptGeneration,kind=editing.value,name=editName.value.trim(),source=editSource.value
      previewRunner?.close()
      let vm
      try{
        if(!name)throw Error('请填写脚本名称')
        vm=runner(kind,source);previewRunner=vm;await vm.ready
        if(gen!==scriptGeneration)return
        if(apply){
          if(!saveScript())return
          selected.value[kind]=name;sources.value[kind]=source
          if(kind==='rx')resetRx();else stopRepeat()
          enabled.value[kind]=true;persist();closeScript()
        }else{
          const values=kind==='rx'?lineAssembler()(sample.value.replace(/(?:\r\n|\r|\n)?$/,'\n')):[sample.value]
          const out=await vm.run(values)
          if(gen===scriptGeneration)preview.value=out.filter(v=>v!==null).map(v=>typeof v==='string'?v:hex(v)).join('\n')||'（无输出）'
        }
        scriptError.value=''
      }catch(e){if(gen===scriptGeneration)scriptError.value=e.message}
      finally{vm?.close();if(previewRunner===vm)previewRunner=null}
    }
    async function importScript(file){
      if(!file)return
      try{
        const limit=sourceLimit(editing.value)
        if(file.size>limit+3)throw Error('脚本过大')
        const gen=scriptGeneration
        const source=new TextDecoder('utf-8',{fatal:true}).decode(await file.arrayBuffer())
        if(gen!==scriptGeneration)return
        if(new TextEncoder().encode(source).length>limit)throw Error('脚本过大')
        loadScript({name:file.name.replace(/\.js$/i,''),source})
      }catch(e){scriptError.value=e.message}
    }
    function editPreset(index=-1,fromDraft=false){
      editIndex.value=index
      const source=index>=0?presets.value[index]:{text:fromDraft?draft.value:'',mode:sendMode.value,encoding:encoding.value,ending:ending.value}
      presetDraft.value={...source,name:source.name||''}
      sendPanel.value='presets'
    }
    function savePreset(){
      const row={...presetDraft.value}
      if(!row.text.length)return
      row.name=row.name.trim()||row.text.trim().split(/\r|\n/)[0].slice(0,40)||'串口命令'
      if(editIndex.value<0)presets.value.push(row)
      else presets.value.splice(editIndex.value,1,row)
      presetDraft.value=null
      persist()
    }
    function removePreset(index){
      if(repeatPreset.value===index)stopRepeat()
      else if(repeatPreset.value!==null&&repeatPreset.value>index)repeatPreset.value--
      presets.value.splice(index,1)
      persist()
    }
    function presetPanel(){
      const p=presetDraft.value
      if(p)return h('div',{class:'sd-preset-editor'},[
        field('命令名称',input(p.name,v=>p.name=v,{placeholder:'例如：查询设备状态'})),
        area(p.text,v=>p.text=v,{'aria-label':'预设命令内容',placeholder:'命令内容',rows:2}),
        h('div',{class:'sd-row'},[
          select('预设格式',p.mode,modes,v=>p.mode=v),select('预设编码',p.encoding,encodings,v=>p.encoding=v),
          select('预设行尾',p.ending,endings,v=>p.ending=v),button('取消',()=>presetDraft.value=null),
          button('保存预设',savePreset,{class:'btn primary',disabled:!p.text.length})])
      ])
      return h('div',{class:'sd-presets'},[
        h('div',{class:'sd-row'},[h('h3',null,'预设命令'),h('small',null,presets.value.length+' 条'),button('新增命令',()=>editPreset()),
          field('间隔 ms',input(interval.value,v=>interval.value=v,{type:'number',min:10,max:3600000,disabled:repeating.value}))]),
        presets.value.length?h('ul',null,presets.value.map((row,i)=>{
          const cmd={...row,script:null},running=repeating.value&&repeatPreset.value===i
          return h('li',{key:i},[
            h('div',{class:'sd-preset-info'},[h('strong',null,row.name||row.text.slice(0,40)),
              h('small',null,row.mode+' · '+row.encoding+' · '+row.ending),h('code',null,row.text)]),
            h('div',{class:'sd-row'},[
              button('单次发送',()=>transmit(cmd,repeatToken),{disabled:!write||sending.value||repeating.value}),
              button(running?'停止定时':'定时发送',()=>startRepeat(cmd,i),{disabled:!write||(!running&&(sending.value||repeating.value))}),
              button('编辑',()=>editPreset(i),{disabled:running}),button('删除',()=>removePreset(i))])
          ])
        })):h('p',null,'还没有预设命令，点击「新增命令」添加。')
      ])
    }
    expose({disconnect})
    onMounted(()=>{window.addEventListener('pagehide',disconnect);refresh()})
    onUnmounted(()=>{window.removeEventListener('pagehide',disconnect);disconnect();persist();page.abort();scriptGeneration++;previewRunner?.close();cancelAnimationFrame(frame)})
    const cfg=(key,label,opts,editable=false)=>field(label,select(label,config.value[key],opts,v=>{config.value[key]=key==='baudRate'?Number(v)||v:v},{editable,disabled:!!connection,placeholder:'选择或输入路径'}))
    const scriptToggle=(kind,label)=>check(label,enabled.value[kind],v=>{enabled.value[kind]=v;if(kind==='rx')resetRx();else stopRepeat()})
    const scriptControls=(kind,label)=>[
      scriptToggle(kind,label),
      select(label+'脚本',selected.value[kind],libraries.value[kind].map(s=>s.name),name=>selectScript(kind,name)),
      button(kind==='rx'?'接收脚本…':'发送脚本…',()=>openScript(kind))
    ]
    const canSend=()=>!!write&&!sending.value&&!repeating.value&&(enabled.value.tx||draft.value.length>0)
    function clearLog(){entries=[];logSize=0;revision.value++}
    function shortcut(e){
      if(!(e.ctrlKey||e.metaKey)||e.altKey||e.shiftKey||e.isComposing||scriptDialog.value?.open||preferences.value?.open)return
      if(e.key.toLowerCase()==='k'){e.preventDefault();clearLog()}
      if(e.key==='Enter'&&sendPanel.value==='send'&&canSend()){e.preventDefault();transmit(command(),repeatToken)}
    }
    return ()=>h('div',{ref:win.layout,class:'sd-layout','data-sidebar':win.sidebar.value,
      style:win.height.value?{'--sd-send-height':win.height.value+'%'}:undefined,onKeydown:shortcut},[
      h('header',{class:'sd-title'},[
        tool('sidebar','连接侧栏',()=>win.sidebar.value=!win.sidebar.value,{'aria-expanded':win.sidebar.value}),
        h('h2',null,'串口调试'),h('div',{class:'sd-tools'},[
          tool('export','导出日志',()=>download('serial.log',display.value)),tool('clear','清空',clearLog),
          tool('settings','显示设置',()=>preferences.value.showModal()),tool('close','关闭',()=>emit('close'))])
      ]),
      h('aside',{class:'sd-side',hidden:!win.sidebar.value},[
        h('div',{class:'sd-side-body'},[
          h('h3',null,[icon('plug'),'本机串口']),
          h('div',{class:'sd-device-head'},['设备',tool('refresh','刷新',refresh)]),
          select('服务端设备',config.value.port,devices.value,v=>config.value.port=v,{editable:true,disabled:!!connection,placeholder:'选择或输入路径'}),
          !devices.value.length&&h('small',null,'未列出设备，可手动输入串口路径。'),
          h('div',{class:'sd-parameters'},[
            cfg('baudRate','波特率',[300,1200,2400,4800,9600,19200,38400,57600,115200,230400,460800,921600,1000000,1500000,2000000],true),
            cfg('dataBits','数据位',[5,6,7,8]),cfg('stopBits','停止位',[1,2]),
            cfg('parity','校验位',[{label:'无',value:'none'},{label:'偶校验',value:'even'},{label:'奇校验',value:'odd'}]),
            h('div',{class:'sd-field'},[h('span',null,'流控'),h('span',null,'无')])])
        ]),
        h('div',{class:'sd-connection'},[
          button(connection?'断开串口':'连接串口',connect,{class:'btn primary','data-connected':!!write,disabled:!connection&&!config.value.port})])
      ]),
      h('section',{class:'sd-receive'},[
        h('div',{class:'sd-row sd-receive-head'},[h('h3',null,'接收监视器'),
          h('div',{class:'sd-segment','aria-label':'接收显示'},modes.map(v=>button(v,()=>mode.value=v,{'aria-pressed':mode.value===v}))),
          ...scriptControls('rx','预处理'),
          h('div',{class:'sd-row sd-visibility'},[check('时间戳',timestamp.value,v=>timestamp.value=v),
            ...['RX','TX','SYS'].map(dir=>check('显示 '+dir,directions.value[dir],v=>directions.value[dir]=v))])]),
        h('div',{class:'sd-row sd-filters'},[
          h('label',{class:'sd-search'},[icon('search'),input(filter.value,v=>filter.value=v,{type:'search',placeholder:'筛选当前缓冲区','aria-label':'筛选日志'})]),
          check('自动换行',wrap.value,v=>wrap.value=v),check('自动滚动',scroll.value,v=>scroll.value=v),
          button(paused.value?'继续显示':'暂停显示',()=>{paused.value=!paused.value;if(!paused.value)redraw()})]),
        h('pre',{ref:consoleEl,class:'sd-log',tabindex:0,'aria-label':'串口收发日志',style:{whiteSpace:wrap.value?'pre-wrap':'pre',fontSize:fontSize.value+'px'}},display.value)
      ]),
      win.divider(),
      h('section',{ref:win.send,class:'sd-send'},[
        ...(sendPanel.value==='presets'?[presetPanel()]:[
        h('div',{class:'sd-row sd-send-head'},[h('h3',null,'发送'),check('HEX 输入',sendMode.value==='HEX',v=>sendMode.value=v?'HEX':'文本',enabled.value.tx),
          ...scriptControls('tx','脚本发送'),
          h('div',{class:'sd-row sd-formats'},[field('编码',select('字符编码',encoding.value,encodings,v=>{encoding.value=v;decoder=new TextDecoder(v);resetRx()})),
            field('行尾',select('发送行尾',ending.value,endings,v=>ending.value=v))])]),
        area(draft.value,v=>draft.value=v,{'aria-label':'发送内容',placeholder:'输入发送内容'}),
        h('div',{class:'sd-row sd-send-actions'},[button('存为预设',()=>editPreset(-1,true),{disabled:!draft.value.length}),
          field('间隔 ms',input(interval.value,v=>interval.value=v,{type:'number',min:10,max:3600000,disabled:repeating.value})),
          button(repeating.value?'停止定时':'定时发送',()=>startRepeat(command()),{disabled:!repeating.value&&!canSend()}),
          button('发送',()=>transmit(command(),repeatToken),{class:'btn primary',disabled:!canSend()})])]),
        notice.value&&h('p',{role:'status',class:'sd-error'},notice.value)
      ]),
      h('footer',{class:'sd-footer'},[
        h('nav',{class:'sd-segment','aria-label':'发送面板'},[
          button('发送区',()=>sendPanel.value='send',{'aria-pressed':sendPanel.value==='send'}),
          button('预设命令',()=>sendPanel.value='presets',{'aria-pressed':sendPanel.value==='presets'})]),
        h('span',{class:'sd-status','data-state':repeating.value?'repeat':state.value,title:config.value.port},repeating.value?'定时发送中':state.value),
        h('span',{class:'sd-count'},'RX '+rxCount.value+' B　 TX '+txCount.value+' B')
      ]),
      h('dialog',{ref:preferences,class:'sd-preferences','aria-label':'显示设置'},[
        h('h2',null,'显示设置'),field('日志字号',input(fontSize.value,v=>fontSize.value=Number(v),{type:'range',min:10,max:24})),
        h('output',null,fontSize.value+' px'),button('完成',()=>{preferences.value.close();persist()})]),
      h('dialog',{ref:scriptDialog,class:'sd-script field-dialog','aria-label':'调试脚本',onCancel:e=>{e.preventDefault();closeScript()}},[
        h('header',null,[h('h2',null,editing.value==='rx'?'接收预处理脚本':'发送生成脚本')]),
        h('aside',{class:'sd-library'},[
          h('div',{class:'sd-row'},[h('h3',null,'脚本库'),button('新建',()=>loadScript({name:'',source:defaults[editing.value]}))]),
          ...(libraries.value[editing.value]||[]).map(s=>button(s.name,()=>loadScript(s),{'aria-pressed':editName.value===s.name}))]),
        h('div',{class:'sd-script-form'},[
          field('脚本名称',input(editName.value,v=>{invalidatePreview();editName.value=v})),
          field('脚本源码',area(editSource.value,v=>{invalidatePreview();editSource.value=v},{class:'sd-code','aria-label':'脚本源码'})),
          h('div',{class:'sd-samples'},[field('预览输入',area(sample.value,v=>{invalidatePreview();sample.value=v},{rows:2})),
            field('预览结果',h('pre',{class:'sd-preview'},preview.value))]),
          scriptError.value&&h('p',{role:'alert'},scriptError.value)]),
        h('footer',{class:'sd-row'},[
          button('保存脚本',saveScript),button('导出 .js',()=>download((editName.value.trim()||'script').replace(/[/:\r\n]/g,'-').replace(/\.js$/i,'')+'.js',editSource.value)),
          button('导入 .js',()=>picker.value.click()),h('input',{ref:picker,type:'file',hidden:true,accept:'.js',onChange:e=>{importScript(e.target.files[0]);e.target.value=''}}),
          button('运行预览',()=>scriptAction(false)),button('取消',closeScript),button('应用并启用',()=>scriptAction(true),{class:'btn primary'})])
      ])
    ])
  }
}
