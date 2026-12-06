// Window controls are local to the web terminal. Serial connections stay in terminal.js.
import {at as ref,T as h,V as onMounted,z as onUnmounted} from '../assets/sceneAssetGeometry-YBcFkxAK.js'

const paths={
  sidebar:'M3 4h18v16H3z M9 4v16',
  export:'M12 15V3m-4 4 4-4 4 4 M6 11H4v10h16V11h-2',
  clear:'M3 6h18 M9 6V3h6v3 M6 6l1 15h10l1-15 M10 10v7m4-7v7',
  settings:'M3 6h7m4 0h7 M3 12h11m4 0h3 M3 18h3m4 0h11 M10 3v6m4 0v6m-8 0v6',
  close:'M6 6l12 12M18 6 6 18',
  refresh:'M20 5v5h-5 M19 10a7.5 7.5 0 1 0 0 6',
  plug:'M8 3v5m8-5v5 M6 8h12v4a6 6 0 0 1-12 0z M12 18v4',
  search:'M15 15l6 6 M17 10a7 7 0 1 1-14 0 7 7 0 0 1 14 0'
}
export function icon(name){
  return h('svg',{viewBox:'0 0 24 24',width:16,height:16,fill:'none',stroke:'currentColor','stroke-width':1.7,'stroke-linecap':'round','stroke-linejoin':'round','aria-hidden':'true'},[
    h('path',{d:paths[name]})
  ])
}
export function tool(name,label,action,attrs={}){
  return h('button',{class:'sd-tool',type:'button',onClick:action,title:label,'aria-label':label,...attrs},[icon(name)])
}
export function useWindowLayout(){
  const layout=ref(null),send=ref(null),sidebar=ref(true),height=ref(null)
  const narrow=matchMedia('(max-width:960px)')
  function resize(){sidebar.value=!narrow.matches}
  onMounted(()=>{resize();narrow.addEventListener('change',resize)})
  onUnmounted(()=>narrow.removeEventListener('change',resize))
  function move(px){
    const total=layout.value.clientHeight
    height.value=Math.min(total*.55,Math.max(165,px))/total*100
  }
  function divider(){
    return h('div',{class:'sd-divider',role:'separator',tabindex:0,'aria-label':'调整收发区高度','aria-orientation':'horizontal',
      'aria-valuenow':Math.round(height.value??28),'aria-valuemin':0,'aria-valuemax':100,
      onPointerdown:e=>{if(e.button===0){e.preventDefault();e.currentTarget.setPointerCapture(e.pointerId)}},
      onPointermove:e=>{if(e.currentTarget.hasPointerCapture(e.pointerId))move(send.value.getBoundingClientRect().bottom-e.clientY)},
      onPointerup:e=>{if(e.currentTarget.hasPointerCapture(e.pointerId))e.currentTarget.releasePointerCapture(e.pointerId)},
      onKeydown:e=>{if(['ArrowUp','ArrowDown'].includes(e.key)){e.preventDefault();move(send.value.clientHeight+(e.key==='ArrowUp'?20:-20))}},
      onDblclick:()=>height.value=null
    })
  }
  return {layout,send,sidebar,height,divider}
}
