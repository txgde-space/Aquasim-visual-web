// The worker reads SQLite pages from this fixed endpoint. Local files use File.slice.
const url='/api/field/map/default'
export async function defaultMapInfo(signal) {
  const response=await fetch(url,{method:'HEAD',cache:'no-store',signal})
  if(response.status===404)return null
  if(!response.ok)throw Error('无法读取服务器默认底图（HTTP '+response.status+'）')
  const size=Number(response.headers.get('Content-Length')),etag=response.headers.get('ETag')
  if(!Number.isSafeInteger(size)||size<=0||!etag)throw Error('服务器默认底图信息无效')
  return {kind:'field-default',name:'default.mbtiles',size,etag}
}

export function serverMapReader(file) {
  return {size:file.size,read(start,length){
    const xhr=new XMLHttpRequest()
    xhr.open('GET',url,false)
    xhr.responseType='arraybuffer'
    xhr.setRequestHeader('Range',`bytes=${start}-${start+length-1}`)
    xhr.setRequestHeader('If-Match',file.etag)
    xhr.send()
    if(xhr.status!==206||xhr.getResponseHeader('ETag')!==file.etag||xhr.response?.byteLength!==length)throw Error('服务器底图分段读取失败')
    return new Uint8Array(xhr.response)
  }}
}
