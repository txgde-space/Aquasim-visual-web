// Each runner owns one interpreter. A preview never shares live script state.
export const defaults={
  rx:'function process(text) {\n    return text;\n}',
  tx:'function generate(input) {\n    return input || "HELLO";\n}'
}
export const sourceLimit=kind=>kind==='rx'?65536:60000
export function runner(kind,source){
  if(new TextEncoder().encode(source).length>sourceLimit(kind))throw Error('脚本过大')
  const frame=document.createElement('iframe')
  frame.hidden=true
  frame.setAttribute('sandbox','allow-scripts')
  const {port1,port2}=new MessageChannel()
  let pending,timer,closed=false
  function close(reason=new Error('脚本已停止')){
    closed=true
    clearTimeout(timer)
    pending?.reject(reason)
    pending=null
    port1.close()
    frame.remove()
  }
  function response(ms){
    return new Promise((resolve,reject)=>{
      pending={resolve,reject}
      timer=setTimeout(()=>close(Error('脚本执行超时')),ms)
    })
  }
  port1.onmessage=({data})=>{
    if(!pending)return
    clearTimeout(timer)
    if(data.error){close(Error(data.error));return}
    pending.resolve(data.outputs)
    pending=null
  }
  const ready=response(5000)
  frame.onload=()=>{
    if(closed)return
    clearTimeout(timer)
    timer=setTimeout(()=>close(Error('脚本初始化超时')),1000)
    frame.contentWindow.postMessage({kind,source},'*',[port2])
  }
  frame.src='/serial-debug/runtime.html'
  document.body.append(frame)
  return {close,ready,async run(values){
    await ready
    if(closed||pending)throw Error('脚本未就绪')
    const result=response(1000)
    port1.postMessage(values)
    return result
  }}
}

export function lineAssembler(){
  let tail='',skipLF=false
  return text=>{
    if(!text)return []
    if(skipLF && text.startsWith('\n'))text=text.slice(1)
    skipLF=text.endsWith('\r')
    const lines=(tail+text).split(/\r\n|\r|\n/)
    tail=lines.pop()
    if(tail.length>65536)throw Error('接收行超过 64 KiB')
    return lines
  }
}
