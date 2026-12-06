import {at as ref,T as h,j as component,z as onUnmounted} from '../assets/sceneAssetGeometry-YBcFkxAK.js'

const showSerialDebug = false

export const SerialDebugButton={
  setup(){
    if (!showSerialDebug) return () => null
    const dialog=ref(null),visible=ref(false),opening=ref(false)
    const terminal=ref(null)
    let Terminal,mounted=true
    onUnmounted(()=>{mounted=false})
    async function open(){
      opening.value=true
      try{
        Terminal=(await import('./terminal.js')).default
        if(mounted){visible.value=true;dialog.value.showModal()}
      }finally{opening.value=false}
    }
    function close(){
      terminal.value?.disconnect()
      visible.value=false
      dialog.value?.close()
    }
    return ()=>h('div',{class:'serial-debug-launcher'},[
      h('button',{type:'button',class:'btn btn-compact field-settings',disabled:opening.value,onClick:open,'aria-haspopup':'dialog'},'串口调试'),
      h('dialog',{ref:dialog,class:'serial-debug field-dialog','aria-label':'串口调试',onClose:()=>{if(!dialog.value?.open)visible.value=false},
        onCancel:e=>{e.preventDefault();close()},
        onKeydown:e=>e.stopPropagation()},visible.value?[component(Terminal,{ref:terminal,onClose:close})]:[])
    ])
  }
}
