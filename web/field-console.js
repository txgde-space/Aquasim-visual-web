// Read-only terminal for a single server-side launch. The raw file is retained per run.
import {at as ref, T as h, j as component, V as onMounted, z as onUnmounted} from './assets/sceneAssetGeometry-YBcFkxAK.js'

// xterm has already applied ANSI editing, tabs and the display width of Unicode cells.
function longestLine(buffer, start, cols, longest){
  while(start>0 && buffer.getLine(start)?.isWrapped)start--
  const cell=buffer.getNullCell()
  let prefix=0
  for(let row=start;row<buffer.length;row++){
    const line=buffer.getLine(row)
    prefix=line.isWrapped?prefix+cols:0
    for(let col=Math.min(line.length,cols)-1;col>=0 && prefix+col+2>longest;col--){
      line.getCell(col,cell)
      if(cell.getCode() && cell.getChars()!==' '){
        longest=Math.max(longest,prefix+col+cell.getWidth())
        break
      }
    }
  }
  return longest
}

const TerminalOutput={
  props:{url:String},
  emits:['contentWidth'],
  setup(props,{emit}){
    const host=ref(null), error=ref(''), omitted=ref(false)
    const controller=new AbortController()
    let term, sizeObserver, timer, offset=null, longest=0, cellWidth=0

    function fit(){
      const box=host.value, screen=box?.querySelector('.xterm-screen')
      if(!screen?.offsetHeight || !box.clientWidth)return
      // Size the terminal for the widest available drawer. Clipping its unused
      // columns lets an incoming line grow without wrapping at the previous width.
      cellWidth=parseFloat(screen.style.width)/term.cols
      if(!cellWidth)return
      const available=parseFloat(getComputedStyle(box).maxWidth)
      const cols=Math.max(10,Math.floor((available-16)/cellWidth))
      const rows=Math.max(2,Math.floor(box.clientHeight*term.rows/screen.offsetHeight))
      if(cols!==term.cols || rows!==term.rows)term.resize(cols,rows)
      emit('contentWidth',Math.ceil(longest*cellWidth))
    }

    async function read(){
      try {
        const response=await fetch(props.url+(offset===null?'':'?offset='+offset),{cache:'no-store',signal:controller.signal})
        if(!response.ok)throw Error('读取运行日志失败（HTTP '+response.status+'）')
        const chunk=new Uint8Array(await response.arrayBuffer())
        if(controller.signal.aborted)return
        const next=Number(response.headers.get('X-Next-Offset'))
        if(offset===null)omitted.value=next>chunk.length
        if(chunk.length){
          const marker=term.registerMarker(-term.buffer.active.cursorY)
          try{
            await new Promise(resolve=>term.write(chunk,resolve))
            if(controller.signal.aborted)return
            // Only the former screen and newly scrolled rows could have changed.
            longest=longestLine(term.buffer.active,Math.max(0,marker?.line??0),term.cols,longest)
            emit('contentWidth',Math.ceil(longest*cellWidth))
          }finally{marker?.dispose()}
        }
        offset=next
        error.value=''
        if(response.headers.get('X-Log-Complete')==='true'||controller.signal.aborted)return
        timer=setTimeout(read,chunk.length>=65536?0:300)
      }catch(e){
        if(controller.signal.aborted)return
        error.value=e.message
        timer=setTimeout(read,2000)
      }
    }
    onMounted(async()=>{
      try{
        await import('./vendor/xterm-5.5.0/xterm.js')
        if(controller.signal.aborted)return
        term=new globalThis.Terminal({disableStdin:true,convertEol:true,scrollback:3000,fontSize:12,
          theme:{background:'#171c22',foreground:'#edf1f5',cursor:'#171c22'},cursorInactiveStyle:'none'})
        term.open(host.value)
        fit()
        sizeObserver=new ResizeObserver(fit)
        sizeObserver.observe(host.value)
        window.addEventListener('resize',fit)
        read()
      }catch(e){if(!controller.signal.aborted)error.value=e.message}
    })
    onUnmounted(()=>{controller.abort();clearTimeout(timer);sizeObserver?.disconnect();window.removeEventListener('resize',fit);term?.dispose()})
    return ()=>h('div',{class:'field-terminal-output'},[
      h('div',{ref:host,class:'field-terminal','aria-label':'脚本标准输出和错误输出'}),
      omitted.value&&h('small',{class:'trial-hint'},'当前显示日志末尾，可下载完整输出。'),
      error.value&&h('p',{role:'alert'},error.value)
    ])
  }
}

export const FieldConsole={
  props:{player:Object,states:Object},
  setup(props){
    const maximized=ref(false),contentWidth=ref(0),measuredRun=ref(null)
    const widthKey='aqua.field.console.widthMode'
    try{maximized.value=localStorage.getItem(widthKey)==='full'}catch{}
    function toggleSize(){
      maximized.value=!maximized.value
      try{localStorage.setItem(widthKey,maximized.value?'full':'auto')}catch{}
    }
    return ()=>{
      const p=props.player,r=p.run.value
      const url=r?.state?'/api/field/trials/runs/'+r.id+'/output':''
      return h('section',{class:maximized.value?'field-console field-console-maximized':'field-console',
        style:{'--field-line-width':(r?.id===measuredRun.value?contentWidth.value:0)+'px'}},[
        h('header',{class:'field-console-header'},[
          h('h2',{class:'drawer-heading'},'脚本运行日志'),
          p.runs.value.length>0&&h('label',{class:'field-lib-input field-console-run'},['试验场次',h('select',{class:'select field-run-time',value:r?.id,disabled:p.locked.value,
            onChange:e=>p.setSource(p.runs.value.find(item=>item.id===e.target.value))},
            p.runs.value.map(item=>h('option',{value:item.id},new Date(item.created).toISOString().slice(0,19).replace('T',' ')+' UTC · '+item.id.slice(0,6))))]),
          r?.workingDirectory&&h('div',{class:'field-console-dir'},['工作目录',h('code',null,r.workingDirectory)]),
          url&&h('div',{class:'trial-actions field-console-actions'},[h('strong',{role:'status'},props.states[r.state]||r.state),
            h('a',{class:'btn btn-compact',href:url+'?download=1',download:''},'下载完整日志'),
            h('a',{class:'btn btn-compact',href:'/api/field/trials/runs/'+r.id+'/journal',download:''},'下载节点日志')]),
          h('button',{class:'btn btn-compact field-console-resize','aria-pressed':maximized.value,onClick:toggleSize},maximized.value?'还原':'放大')
        ]),
        r?.detail&&h('p',{role:'status'},r.detail),
        url?component(TerminalOutput,{key:r.id,url,onContentWidth:width=>{measuredRun.value=r.id;contentWidth.value=width}}):h('p',{class:'trial-hint'},r?'此场次未通过网页启动脚本':'启动试验后，这里显示脚本输出。'),
        p.issue.value&&h('p',{role:'alert'},p.issue.value)
      ])
    }
  }
}
