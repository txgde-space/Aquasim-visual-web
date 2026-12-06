const $=id=>document.getElementById(id)
const query=new URLSearchParams(location.search)
const dark=(query.get('theme') || (matchMedia('(prefers-color-scheme: dark)').matches?'dark':'light'))==='dark'
document.documentElement.dataset.theme=dark?'dark':'light'
const base='/vendor/monaco-0.55.1/vs'
const tabs=new Map()
const treeItems=new Map(), directoryLoads=new Map()
let editor,active,navigation=0
function status(message,error=false){$('status').textContent=message;$('status').dataset.error=error}

let discarding=false
if(query.get('embedded')==='1' && window.parent!==window){
  document.body.classList.add('embedded')
  document.querySelector('aside h2').after($('project'))
  window.canCloseFieldEditor=()=>{
    const open=[...tabs.values()]
    if(open.some(tab=>tab.saving)){status('正在保存，请稍后关闭');return false}
    if(open.some(tab=>tab.dirty)&&!window.confirm('放弃未保存的源码修改并关闭编辑器？'))return false
    discarding=true
    return true
  }
}

function editorAPI(){
  window.require.config({paths:{vs:base},'vs/nls':{availableLanguages:{'*':'zh-cn.js'}}})
  return new Promise((resolve,reject)=>window.require(['vs/editor/editor.main'],()=>resolve(window.monaco),reject))
}
const ready=editorAPI().then(api=>{
  editor=api.editor.create($('editor'),{model:null,theme:dark?'vs-dark':'vs',automaticLayout:true,
    fontSize:14,minimap:{enabled:false},scrollBeyondLastLine:false})
  return api
})
ready.catch(err=>status('编辑器加载失败：'+err.message,true))

async function request(path,options={}){
  const params=new URLSearchParams({profile:query.get('profile')||'',path})
  if(query.has('root'))params.set('root',query.get('root'))
  const response=await fetch('/api/field/trials/files?'+params,{cache:'no-store',...options})
  const data=await response.json()
  if(!response.ok)throw Error(data.error||response.statusText)
  return data
}
function button(label,action,title){
  const btn=document.createElement('button');btn.type='button';btn.textContent=label;btn.onclick=action
  if(title)btn.title=title
  return btn
}
function updateSave(){
  $('save').textContent=active?.local?'下载副本':'保存'
  $('save').disabled=!active||active.saving||(!active.local&&!active.dirty)
}
function mark(tab){
  tab.label.textContent=(tab.dirty?'● ':'')+tab.name
  tab.el.setAttribute('aria-current',String(tab===active))
}
function select(tab){
  if(active){active.view=editor.saveViewState();active.el.setAttribute('aria-current','false')}
  if(active&&!active.local)treeItems.get(active.path)?.removeAttribute('aria-current')
  active=tab
  if(tab&&!tab.local)treeItems.get(tab.path)?.setAttribute('aria-current','page')
  editor.setModel(tab?.model||null)
  $('empty').hidden=!!tab;$('editor').hidden=!tab
  if(tab){
    if(tab.view)editor.restoreViewState(tab.view)
    mark(tab);tab.el.scrollIntoView({block:'nearest',inline:'nearest'});editor.focus()
  }
  $('language').textContent=tab?.model.getLanguageId()||''
  updateSave()
}
function closeTab(tab){
  if(tab.saving||tab.dirty&&!window.confirm('放弃 '+tab.name+' 的未保存修改？'))return
  tabs.delete(tab.key)
  if(active===tab)select([...tabs.values()].at(-1))
  tab.el.remove();tab.model.dispose()
}
function language(name){
  const ext=name.split('.').pop().toLowerCase()
  if(['cc','cpp','cxx','c','h','hh','hpp','hxx','inc','ipp','tpp'].includes(ext))return 'cpp'
  if(['cfg','conf','ini'].includes(ext))return 'ini'
  return ({sh:'shell',json:'json',yaml:'yaml',yml:'yaml'})[ext]||'plaintext'
}
async function openTab(path,content,version,local=false){
  const api=await ready
  const key=(local?'local:':'project:')+path
  if(tabs.has(key)){select(tabs.get(key));return}
  const model=api.editor.createModel(content,language(path),api.Uri.from({scheme:local?'local':'project',path:'/'+path}))
  const tab={key,name:path.split('/').pop(),path,local,model,version,dirty:false,saved:model.getAlternativeVersionId()}
  tab.el=document.createElement('div');tab.el.className='tab'
  tab.label=button(tab.name,()=>select(tab),path);const close=button('×',()=>closeTab(tab),'关闭 '+tab.name)
  close.setAttribute('aria-label','关闭 '+tab.name)
  tab.el.append(tab.label,close);$('tabs').append(tab.el);tabs.set(key,tab)
  model.onDidChangeContent(()=>{tab.dirty=model.getAlternativeVersionId()!==tab.saved;mark(tab);updateSave()})
  select(tab)
}
function directoryMessage(group,message,error=false){
  const hint=document.createElement('p')
  hint.textContent=message
  hint.setAttribute('role',error?'alert':'status')
  group.replaceChildren(hint)
}
function treeEntry(parent,item){
  const path=parent?parent+'/'+item.name:item.name
  if(!item.directory){
    const row=button(item.name,()=>goTo(path),path)
    treeItems.set(path,row)
    return row
  }
  const branch=document.createElement('details')
  const label=document.createElement('summary')
  label.textContent=item.name
  label.title=path
  const children=document.createElement('div')
  children.className='tree-children'
  branch.append(label,children)
  treeItems.set(path,branch)
  branch.ontoggle=()=>{
    if(branch.open)loadDirectory(path,children).catch(()=>{}) // Error is shown in this branch.
  }
  return branch
}
function loadDirectory(path,group){
  if(directoryLoads.has(path))return directoryLoads.get(path)
  directoryMessage(group,'正在读取…')
  const load=request(path).then(data=>{
    if(!data.entries)throw Error('该路径不是目录')
    if(!path){$('project').textContent=data.root;$('project').title=data.root}
    const entries=data.entries.map(item=>treeEntry(path,item))
    if(entries.length)group.replaceChildren(...entries)
    else directoryMessage(group,'此目录没有可编辑文件')
  }).catch(err=>{
    directoryLoads.delete(path)
    directoryMessage(group,err.message,true)
    throw err
  })
  directoryLoads.set(path,load)
  return load
}
async function goTo(path){
  const token=++navigation
  try{
    await loadDirectory('',$('files'))
    let current=''
    for(const name of path.split('/').filter(Boolean)){
      if(token!==navigation)return
      current=current?current+'/'+name:name
      const item=treeItems.get(current)
      if(!item)throw Error('未找到可浏览的路径：'+current)
      if(item.tagName==='DETAILS'){
        item.open=true
        await loadDirectory(current,item.lastElementChild)
      }else if(current!==path){
        throw Error('该路径不是目录：'+current)
      }
    }
    if(token!==navigation)return
    const row=treeItems.get(path)
    if(!row)return
    const target=row.tagName==='DETAILS'?row.firstElementChild:row
    target.scrollIntoView({block:'nearest'})
    if(row.tagName==='DETAILS'){status(path);return}
    const existing=tabs.get('project:'+path)
    if(existing){select(existing);status(path);return}
    const [data]=await Promise.all([request(path),ready])
    if(token!==navigation)return
    await openTab(path,data.content,data.version)
    status(path)
  }catch(e){if(token===navigation)status(e.message,true)}
}
async function save(){
  const tab=active
  if(!tab||tab.saving||(!tab.local&&!tab.dirty))return
  const text=tab.model.getValue(monaco.editor.EndOfLinePreference.TextDefined,true)
  const saved=tab.model.getAlternativeVersionId()
  tab.saving=true;updateSave()
  try{
    if(tab.local){
      const url=URL.createObjectURL(new Blob([text],{type:'text/plain;charset=utf-8'}))
      const link=document.createElement('a');link.href=url;link.download=tab.name;link.click();setTimeout(()=>URL.revokeObjectURL(url),1000)
    }else{
      const data=await request(tab.path,{method:'PUT',headers:{'If-Match':tab.version,'Content-Type':'text/plain;charset=utf-8'},body:text})
      tab.version=data.version
    }
    tab.saved=saved;tab.dirty=tab.model.getAlternativeVersionId()!==saved
    status((tab.local?'已下载副本　':'已保存　')+tab.path)
  }catch(e){status(e.message,true)}
  finally{tab.saving=false;mark(tab);updateSave()}
}
$('save').onclick=save
$('go').onsubmit=e=>{e.preventDefault();goTo($('path').value.trim().replace(/^\.\//,'').replace(/\/+$/,''))}
$('open-local').onclick=()=>$('picker').click()
$('picker').onchange=async e=>{
  const files=[...e.target.files];e.target.value=''
  try{for(const f of files){
    if(f.size>1048576)throw Error('文件超过 1 MiB')
    const text=new TextDecoder('utf-8',{fatal:true,ignoreBOM:true}).decode(await f.arrayBuffer())
    if(text.includes('\0'))throw Error('请选择文本文件')
    await openTab(f.name,text,'',true);status('本机文件 · 修改后可下载副本')
  }}catch(err){status(err.message,true)}
}
window.addEventListener('keydown',e=>{if((e.ctrlKey||e.metaKey)&&e.key.toLowerCase()==='s'){e.preventDefault();save()}},true)
window.addEventListener('beforeunload',e=>{if(!discarding&&[...tabs.values()].some(t=>t.dirty)){e.preventDefault();e.returnValue=''}})
$('editor').hidden=true
goTo(query.get('file')||'')
