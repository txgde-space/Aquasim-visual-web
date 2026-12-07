// Field-only experiment files. The server owns the library so other browsers can reopen it.
import {at as ref, w as computed, T as h, Z as watch, V as onMounted, z as onUnmounted} from './assets/sceneAssetGeometry-YBcFkxAK.js'
import {fieldTrial, parseTrial, setupLaunchFields} from './field-trial.js'

export async function api(path, options = {}) {
  const response = await fetch('/api/field/trials/' + path, {cache:'no-store', ...options})
  const data = await response.json()
  if (!response.ok) throw Error(data.error || response.statusText)
  return data
}
export const post = value => ({method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify(value)})
export const btn = (label, click, options = {}) => h('button',{type:'button',class:'btn btn-compact',onClick:click,...options},label)
const input = (label,value,change,attrs = {}) => h('label',{class:'field-lib-input'},[h('span',null,label),
  h('input',{class:'select',value,onInput:e=>change(e.target.value),...attrs})])

export function setupLibrary(documentJson, importFile, newExperiment, player, matchesTemplate, router) {
  const adapters=ref([]), files=ref([]), message=ref(''), busy=ref(false)
  const selected=player.selected, abort=new AbortController()
  let initial=null
  const baselineKey='aquasim_field_saved_sections_v1'
  const stableJSON=value=>JSON.stringify(value,(_key,item)=>item && typeof item==='object' && !Array.isArray(item)
    ? Object.fromEntries(Object.keys(item).sort().map(key=>[key,item[key]])) : item)
  function sections(doc) {
    const trial={...doc.fieldTrial}
    if(trial.originMode==='map')delete trial.origin
    const nodes=(doc.editor?.nodes??doc.nodes??[]).map(n=>[n.node_id??n.id,n.x,n.y,n.z??0])
    return {parameters:stableJSON(trial),topology:JSON.stringify(nodes)}
  }
  const currentSections=computed(()=>sections(JSON.parse(documentJson.value)))
  const saved=ref(currentSections.value)
  let knownBaseline=false
  try {
    const prior=JSON.parse(localStorage.getItem(baselineKey))
    if(prior && prior.id===selected.value && typeof prior.values?.parameters==='string' &&
        typeof prior.values?.topology==='string') {saved.value=prior.values;knownBaseline=true}
  } catch {}
  function remember(values) {
    saved.value=values
    try{localStorage.setItem(baselineKey,JSON.stringify({id:selected.value,values}))}catch{}
  }
  const dirty=computed(()=>['parameters','topology'].some(key=>currentSections.value[key]!==saved.value[key]))
  const allowDiscard=()=>!dirty.value||window.confirm('节点位置或试验参数有未保存的更改，确定离开当前试验吗？')
  const unload=event=>{if(dirty.value){event.preventDefault();event.returnValue=''}}
  watch(dirty,value=>{
    if(value)window.addEventListener('beforeunload',unload)
    else window.removeEventListener('beforeunload',unload)
  },{immediate:true,flush:'sync'})
  const removeGuard=router.beforeEach((to,from)=>from.path.replace(/\/$/,'')!=='/field'||to.path===from.path||allowDiscard())
  onUnmounted(()=>{removeGuard();window.removeEventListener('beforeunload',unload)})
  onUnmounted(()=>abort.abort())
  async function adapterChoices(id) {
    const path=id?'adapters?'+new URLSearchParams({profile:id}):'adapters?draft=1'
    return api(path,{signal:abort.signal})
  }
  async function list() {
    const options={signal:abort.signal}
    const profiles=await api('profiles',options)
    const choices=await adapterChoices(profiles.some(f=>f.id===selected.value)?selected.value:'')
    files.value=profiles
    adapters.value=choices
  }
  async function action(task) {
    if(busy.value)return
    busy.value=true
    try {message.value='';await task()} catch(err){if(!abort.signal.aborted)message.value=err.message}
    finally {busy.value=false}
  }
  async function open(file,id) {
    const choices=await adapterChoices(id)
    if(!allowDiscard())return
    if(!await importFile(file)||abort.signal.aborted)throw Error('配置导入失败，请检查节点和参数格式')
    adapters.value=choices
    selected.value=id
    message.value=id?'':'已导入配置'
    initial=JSON.parse(documentJson.value)
    remember(id?currentSections.value:{parameters:'',topology:''})
  }
  async function select(item) {
    const data=await api('profiles/'+item.id,{signal:abort.signal})
    await open(new File([JSON.stringify(data)],item.name+'.json'),item.id)
  }
  onMounted(()=>action(async()=>{
    await list()
    const current=files.value.find(item=>item.id===selected.value)
    if(!current && selected.value==='swarm-five' && fieldTrial.value.adapter==='swarm-lake-v1'){
      // An old untouched demo was auto-selected. Preserve a draft with user edits.
      const response=await fetch('/api/field/trials/profiles/swarm-five',{signal:abort.signal})
      if(response.ok && matchesTemplate(await response.json()))await reset()
    }
    if(current && !localStorage.getItem('aquasim_field_experiment_v1'))await select(current)
    else if(current && !knownBaseline){
      const stored=await api('profiles/'+current.id,{signal:abort.signal})
      remember(sections({...stored,fieldTrial:parseTrial(stored.fieldTrial)}))
    }else if(!current){
      if(!knownBaseline && localStorage.getItem('aquasim_field_experiment_v1')){
        remember(sections({fieldTrial:parseTrial(undefined),nodes:[]}))
      }
      selected.value=''
    }
    remember(saved.value)
  }))
  async function reset(){const choices=await adapterChoices('');if(!allowDiscard())return;adapters.value=choices;newExperiment();selected.value='';initial=JSON.parse(documentJson.value);remember(currentSections.value);message.value=''}
  async function save(scope,asNew=false){
    if(player.locked.value)return
    let doc=JSON.parse(documentJson.value)
    if(!selected.value&&!asNew&&scope==='parameters'){
      const base=initial??{...doc,nodes:[],editor:{...doc.editor,nodes:[],selectedIds:[],canvas:undefined}}
      doc={...base,fieldTrial:doc.fieldTrial}
    }
    if(scope==='topology'){
      const current=new Map(player.nodes.value.map(n=>[n.node_id,n]))
      const positions=(nodes,idKey)=>nodes.map(n=>{
        const pos=current.get(n[idKey]);return pos?{...n,x:pos.x,y:pos.y,z:pos.z??n.z}:n
      })
      doc.nodes=positions(doc.nodes,'id')
      doc.editor.nodes=positions(doc.editor.nodes,'node_id')
      for(const n of current.values())if(!doc.nodes.some(row=>row.id===n.node_id)){
        const point={name:n.name,x:n.x,y:n.y,z:n.z??0,role:n.role??'node'}
        doc.nodes.push({...point,id:n.node_id})
        doc.editor.nodes.push({...point,node_id:n.node_id})
      }
    }
    const creating=asNew||!selected.value
    const written=sections(doc)
    const data=await api('profiles',{...post({id:asNew?'':selected.value,copyFrom:asNew?selected.value:undefined,scope,document:doc}),signal:abort.signal})
    selected.value=data.id
    remember(creating?written:{...saved.value,[scope]:written[scope]})
    await list()
    message.value=scope==='topology'?'已保存当前拓扑位置':'已保存试验参数'
  }
  const scriptName=computed(()=>{
    if (!selected.value) return '未选择试验'
    const path=fieldTrial.value.launchScript.trim()
    return path.split(/[\\/]/).pop() || '未设置启动脚本'
  })
  return {scriptName,adapters,files,message,busy,locked:player.locked,selected,action,open,select,reset,save,list}
}

export const FieldLibrary={
  props:{library:Object},
  setup(props){
    const picker=ref(null), lib=props.library
    return ()=>h('section',{class:'field-library','aria-label':'试验库'},[
      h('h2',{class:'drawer-heading'},'试验库'),
      !lib.selected.value&&h('span',{class:'field-file','aria-current':'true'},fieldTrial.value.name||'新的试验'),
      h('div',{class:'field-library-files'},lib.files.value.map(item=>btn(item.folder||item.script&&item.script!==item.name?[h('span',null,item.name),h('small',null,[item.folder,item.script].filter(Boolean).join('/'))]:item.name,
        ()=>lib.action(()=>lib.select(item)),{key:item.id,class:'field-file',title:item.script||item.name,disabled:lib.busy.value||lib.locked.value,'aria-pressed':lib.selected.value===item.id}))),
      h('div',{class:'trial-actions'},[btn('新建',()=>lib.action(lib.reset),{disabled:lib.busy.value||lib.locked.value}),btn('导入配置',()=>picker.value.click(),{disabled:lib.busy.value||lib.locked.value}),btn('刷新',()=>lib.action(lib.list),{disabled:lib.busy.value})]),
      h('input',{ref:picker,type:'file',hidden:true,accept:'.json',onChange:e=>{const f=e.target.files[0];e.target.value='';if(f)lib.action(()=>lib.open(f,''))}})
    ])
  }
}

function setupProjectControls(library) {
  const picker=ref(null), listing=ref(null), path=ref(''), error=ref(''), loading=ref(false)
  const editorDialog=ref(null), frame=ref(null), editorURL=ref('')
  let request
  onUnmounted(()=>request?.abort())

  async function browse(name) {
    request?.abort()
    const controller=new AbortController()
    request=controller
    loading.value=true
    error.value=''
    path.value=name
    try {
      const data=await api('directories?'+new URLSearchParams({path:name,profile:library.selected.value||''}),{signal:controller.signal})
      if(controller.signal.aborted)return
      listing.value=data
      path.value=data.path
    } catch(err) {
      if(!controller.signal.aborted)error.value=err.message
    } finally {
      if(!controller.signal.aborted)loading.value=false
    }
  }
  function openPicker() {
    listing.value=null
    picker.value.showModal()
    browse(fieldTrial.value.ns3Root||'')
  }
  function selectDirectory() {
    fieldTrial.value={...fieldTrial.value,ns3Root:listing.value.path}
    picker.value.close()
  }
  function openEditor(event) {
    const profile=library.selected.value||'', root=fieldTrial.value.ns3Root||''
    const params=new URLSearchParams({profile,embedded:'1'})
    if(profile||root)params.set('root',root)
    const theme=event.currentTarget.closest('[data-theme]')?.dataset.theme
    if(theme)params.set('theme',theme)
    editorURL.value='/field-editor.html?'+params
    editorDialog.value.showModal()
  }
  function closeEditor() {
    if(frame.value?.contentWindow?.canCloseFieldEditor?.()===false)return
    editorDialog.value.close()
    editorURL.value=''
  }
  return ()=>h('div',{class:'trial-actions field-project-controls'},[
    btn('选择服务器目录',openPicker,{'aria-haspopup':'dialog'}),
    btn('协议源码',openEditor,{'aria-haspopup':'dialog'}),
    h('dialog',{ref:picker,class:'field-trial-dialog field-directory-dialog','aria-label':'选择服务器目录',
      onClose:()=>request?.abort(),onKeydown:e=>e.stopPropagation()},[
      h('h2',null,'选择服务器目录'),
      h('form',{onSubmit:e=>{e.preventDefault();browse(path.value)}},[
        input('服务器路径',path.value,v=>path.value=v,{spellcheck:false,autocomplete:'off'}),
        h('button',{type:'submit',class:'btn btn-compact'},'前往')
      ]),
      h('div',{class:'trial-actions field-directory-nav'},[
        btn('上一级',()=>browse(listing.value.parent),{disabled:loading.value||!listing.value||listing.value.parent===listing.value.path}),
        btn('起始目录',()=>browse(''))
      ]),
      h('div',{class:'field-directory-list','aria-label':'子目录','aria-busy':loading.value},[
        loading.value?h('p',{role:'status'},'正在读取目录…'):
          error.value?h('p',{role:'alert'},error.value):
          listing.value?.children.length?listing.value.children.map(item=>
            btn(item.name,()=>browse(item.path),{key:item.path,class:'field-directory-entry'})):
          h('p',null,'此目录没有子目录')
      ]),
      h('div',{class:'trial-actions'},[
        btn('取消',()=>picker.value.close()),
        btn('选择此目录',selectDirectory,{class:'btn primary',disabled:loading.value||!!error.value||!listing.value||path.value!==listing.value.path})
      ])
    ]),
    h('dialog',{ref:editorDialog,class:'field-trial-dialog field-source-dialog','aria-label':'协议源码',
      onCancel:e=>{e.preventDefault();closeEditor()},onKeydown:e=>e.stopPropagation()},[
      h('header',null,[h('h2',null,'协议源码'),btn('关闭',closeEditor)]),
      editorURL.value&&h('iframe',{ref:frame,src:editorURL.value,title:'协议源码编辑器'})
    ])
  ])
}

const adapterExample = `function decode(bytes) {
  // 示例协议：第一个字节是发送节点号，请按实际帧格式修改。
  if (bytes.length < 1) throw Error('缺少发送节点号')
  return {sender: bytes[0], kind: '数据帧'}
}
`

function setupAdapterEditor(lib) {
  const dialog=ref(null), id=ref(''), code=ref(''), sample=ref('01')
  const version=ref(''), error=ref(''), result=ref(''), busy=ref(false)
  const abort=new AbortController()
  onUnmounted(()=>abort.abort())
  let profile='', original='', originalId=''
  const editable=computed(()=>lib.adapters.value.some(a=>a.id===fieldTrial.value.adapter && a.editable))
  const endpoint=()=> 'adapters/'+encodeURIComponent(id.value)+'?'+new URLSearchParams({profile})

  async function open(edit) {
    if(!lib.selected.value)await lib.save('parameters')
    profile=lib.selected.value
    id.value=edit?fieldTrial.value.adapter:''
    const draft=edit?await api(endpoint(),{signal:abort.signal}):{content:adapterExample,version:''}
    if(abort.signal.aborted || profile!==lib.selected.value)return
    original=code.value=draft.content
    originalId=id.value
    version.value=draft.version
    sample.value=edit?'':'01'
    error.value=result.value=''
    dialog.value.showModal()
  }
  function close() {
    if(busy.value)return
    if((code.value!==original || id.value!==originalId) && !window.confirm('放弃未保存的适配器修改？'))return
    dialog.value.close()
  }
  async function submit(saveFile) {
    if(busy.value || !dialog.value?.open)return
    result.value=error.value=''
    if(!/^[a-z0-9_-]{1,80}$/.test(id.value)){
      error.value='编号请使用 1–80 位小写字母、数字、横线或下划线'
      return
    }
    busy.value=true
    try {
      if(profile!==lib.selected.value)throw Error('当前试验已切换，请重新打开适配器')
      if(saveFile){
        const headers=version.value?{'If-Match':version.value}:{'If-None-Match':'*'}
        const saved=await api(endpoint(),{method:'PUT',headers,body:code.value,signal:abort.signal})
        version.value=saved.version
        original=code.value
        originalId=id.value
        await lib.list()
        if(abort.signal.aborted || profile!==lib.selected.value)return
        fieldTrial.value={...fieldTrial.value,adapter:id.value}
        lib.message.value='已保存 '+id.value+'.adapter.js。点击「保存参数」可保存试验的适配器选择。'
        dialog.value.close()
      }else{
        const decoded=await api(endpoint(),{...post({content:code.value,hex:sample.value}),signal:abort.signal})
        result.value=JSON.stringify(decoded,null,2)
      }
    }catch(err){if(!abort.signal.aborted)error.value=err.message}
    finally{busy.value=false}
  }
  function update(target,value){target.value=value; result.value=error.value=''}
  return ()=>h('div',{class:'trial-actions'},[
    btn(lib.selected.value?'新建适配器':'保存试验并新建适配器',()=>lib.action(()=>open(false)),{disabled:lib.busy.value}),
    editable.value&&btn('编辑适配器',()=>lib.action(()=>open(true)),{disabled:lib.busy.value}),
    h('dialog',{ref:dialog,class:'field-trial-dialog field-adapter-dialog','aria-label':'适配器编辑器',
      onCancel:e=>{e.preventDefault();close()},onKeydown:e=>{
        e.stopPropagation()
        if((e.ctrlKey||e.metaKey)&&e.key.toLowerCase()==='s'){e.preventDefault();submit(true)}
      }},[
      h('h2',null,version.value?'编辑适配器':'新建适配器'),
      input('适配器编号',id.value,v=>update(id,v),{maxlength:80,placeholder:'如 lake-report',disabled:busy.value||!!version.value,spellcheck:false}),
      h('label',null,['解包代码 · JavaScript',h('textarea',{class:'select',rows:12,value:code.value,spellcheck:false,
        disabled:busy.value,onInput:e=>update(code,e.target.value)})]),
      input('样例帧 · 十六进制',sample.value,v=>update(sample,v),{placeholder:'如 01 02 03',spellcheck:false,disabled:busy.value}),
      result.value&&h('pre',{'aria-label':'解码结果',role:'status'},result.value),
      error.value&&h('p',{role:'alert'},error.value),
      h('div',{class:'trial-actions'},[btn('关闭',close,{disabled:busy.value}),btn('试解码',()=>submit(false),{disabled:busy.value}),
        btn('保存适配器',()=>submit(true),{class:'btn primary',disabled:busy.value})])
    ])
  ])
}

export const FieldParameters={
  props:{library:Object,disabled:Boolean,nodes:Array},
  emits:['export'],
  setup(props,{emit}){
    const lib=props.library
    const projectControls=setupProjectControls(lib)
    const adapterEditor=setupAdapterEditor(lib)
    const launchFields=setupLaunchFields(()=>props.disabled)
    function edit(key,value){fieldTrial.value={...fieldTrial.value,[key]:value}}
    return ()=>{
      const trial=fieldTrial.value
      return h('div',{class:'field-parameters'},[
        h('fieldset',{class:'field-settings-block',disabled:props.disabled},[
          h('h3',null,'试验参数'),
          input('试验名称',trial.name,v=>edit('name',v),{maxlength:100}),
          input('场次标识',trial.runId||'',v=>edit('runId',v),{maxlength:80,placeholder:'同一场湖试的各台机器填写相同标识'}),
          h('label',{class:'field-lib-input'},['本机观测节点',h('select',{class:'select',value:trial.observerNodeId??'',
            onChange:e=>edit('observerNodeId',e.target.value?Number(e.target.value):null)},[
            h('option',{value:''},'从本机日志识别'),
            ...props.nodes.map(n=>h('option',{key:n.node_id,value:n.node_id},n.name||'N'+n.node_id))
          ])]),
          input('ns-3 运行根目录',trial.ns3Root||'',v=>edit('ns3Root',v),{placeholder:'例如 /data/ns3/lake-five',spellcheck:false}),
          projectControls(),
          h('small',{class:'trial-hint'},'启动脚本和协议源码共用此目录。留空使用启动脚本所在目录。'),
          ...launchFields(),
          h('label',{class:'field-lib-input'},['收包协议适配器',h('select',{class:'select',value:trial.adapter,onChange:e=>edit('adapter',e.target.value)},
            lib.adapters.value.map(a=>h('option',{value:a.id},a.name)))]),
          adapterEditor(),
        ]),
        h('section',{class:'field-settings-block'},[
          h('h3',null,'保存与导出'),
          h('div',{class:'trial-actions'},[
            btn('保存参数',()=>lib.action(()=>lib.save('parameters')),{disabled:props.disabled||lib.busy.value}),
            btn('保存当前拓扑位置',()=>lib.action(()=>lib.save('topology')),{disabled:props.disabled||lib.busy.value||!lib.selected.value}),
            lib.selected.value&&btn('另存为',()=>lib.action(()=>lib.save('',true)),{disabled:props.disabled||lib.busy.value}),
            btn('导出试验配置',()=>emit('export'))]),
          lib.message.value&&h('p',{role:'status',class:'trial-hint'},lib.message.value)
        ])
      ])
    }
  }
}
