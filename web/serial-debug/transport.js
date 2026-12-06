const base='/api/serial-debug/'
async function checked(url,options){
  const response=await fetch(base+url,{cache:'no-store',...options})
  if(!response.ok)throw Error((await response.text()).trim()||response.statusText)
  return response
}
export async function ports(signal){return (await checked('ports',{signal})).json()}
export async function stream(config,signal,onOpen,onData){
  const response=await checked('connect',{signal,method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(config)})
  const reader=response.body.pipeThrough(new TextDecoderStream()).getReader()
  let buffer='',release
  try{
    for(;;){
      const {value,done}=await reader.read()
      if(done)throw Error('串口连接已结束')
      buffer+=value
      let end
      while((end=buffer.indexOf('\n'))>=0){
        const msg=JSON.parse(buffer.slice(0,end))
        buffer=buffer.slice(end+1)
        if(msg.error)throw Error(msg.error)
        if(msg.session){
          const session=msg.session
          release=()=>{fetch(base+'disconnect',{method:'POST',headers:{'X-Serial-Session':session},keepalive:true}).catch(()=>{})}
          if(signal.aborted){release();return}
          signal.addEventListener('abort',release,{once:true})
          onOpen(async packet=>{
            const headers={'X-Serial-Session':session}
            if(packet.encoding){
              headers['X-Serial-Encoding']=packet.encoding
              headers['X-Serial-Ending']=packet.ending
            }
            const reply=await checked('write',{signal,method:'POST',headers,body:packet.data})
            return packet.encoding?new Uint8Array(await reply.arrayBuffer()):packet.data
          })
        }
        if(msg.data)await onData(Uint8Array.from(atob(msg.data),c=>c.charCodeAt(0)))
      }
    }
  }finally{
    if(release)signal.removeEventListener('abort',release)
    reader.releaseLock()
  }
}
export function hex(bytes){return Array.from(bytes,b=>b.toString(16).padStart(2,'0').toUpperCase()).join(' ')}
export function wirePayload(input,mode,ending,encoding){
  if(input instanceof Uint8Array)return {data:input}
  if(!input.length)throw Error('请输入发送内容')
  if(mode!=='HEX')return {data:input,encoding,ending:ending==='无'?'none':ending}
  const compact=input.replace(/\s/g,'')
  if(!/^(?:[\da-f]{2})+$/i.test(compact))throw Error('HEX 需要成对的十六进制数字')
  const data=Uint8Array.from(compact.match(/../g),s=>parseInt(s,16))
  const suffix={无:[],CR:[13],LF:[10],CRLF:[13,10]}[ending]
  if(data.length+suffix.length>65536)throw Error('单次发送最多 64 KiB')
  const out=new Uint8Array(data.length+suffix.length)
  out.set(data);out.set(suffix,data.length)
  return {data:out}
}
