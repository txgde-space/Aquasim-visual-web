// Each mounted field canvas owns its edit history. Playback observations never enter it.
import {at as ref, w as computed, Z as watch, V as onMounted, z as onUnmounted, R as nextTick} from './assets/sceneAssetGeometry-YBcFkxAK.js'
import {fieldTrial, restoreMapOrigin, setFieldOrigin} from './field-trial.js'

const historyLimit = 100
const textControl = 'input,textarea,select,[role="textbox"],[role="combobox"],[role="spinbutton"]'

export function editingFieldText(event) {
  return [event.target, document.activeElement].some(el=>el?.isContentEditable || el?.closest?.(textControl)) ||
    !!document.querySelector('dialog[open],[aria-modal="true"]')
}

export function fieldDeleteShortcut({active, toggle, removeSelected}) {
  let pending = null
  function cancel() {
    clearTimeout(pending)
    pending = null
  }
  onMounted(()=>{
    window.addEventListener('blur',cancel)
    window.addEventListener('pointerdown',cancel,true)
    document.addEventListener('focusin',cancel)
    document.addEventListener('visibilitychange',cancel)
  })
  onUnmounted(()=>{
    cancel()
    window.removeEventListener('blur',cancel)
    window.removeEventListener('pointerdown',cancel,true)
    document.removeEventListener('focusin',cancel)
    document.removeEventListener('visibilitychange',cancel)
  })
  watch(active,cancel)
  return event=>{
    if (event.key !== 'Delete' || event.ctrlKey || event.metaKey || event.altKey || event.shiftKey ||
        !active() || editingFieldText(event) || event.target?.closest?.('[role="alertdialog"]')) {
      cancel()
      return false
    }
    event.preventDefault()
    if (event.repeat) return true
    if (pending !== null) {
      cancel()
      toggle()
    } else {
      pending = setTimeout(()=>{
        pending = null
        if (active()) removeSelected()
      },300)
    }
    return true
  }
}

export function fieldEditHistory({editor, marker, measure, locks, ranges, dragging, active, closePanels, draw}) {
  const entries = []
  const cursor = ref(-1), count = ref(0)
  const canUndo = computed(()=>cursor.value > 0)
  const canRedo = computed(()=>cursor.value + 1 < count.value)
  const state = computed(()=>JSON.stringify({
    nodes:editor.editNodes.value, marker:marker.value, lines:measure.measurementLines.value,
    locks:locks.value, ranges:ranges.value,
    origin:fieldTrial.value.originMode === 'manual' ? fieldTrial.value.origin : null
  }))
  function record() {
    if (dragging()) return
    const data = state.value, selected = [...editor.selectedIds.value]
    if (entries[cursor.value]?.data === data) {
      entries[cursor.value].selected = selected
      return
    }
    entries.splice(cursor.value+1, Infinity, {data,selected})
    if (entries.length > historyLimit+1) entries.shift()
    count.value = entries.length
    cursor.value = entries.length-1
  }
  onMounted(()=>nextTick(record))
  watch(()=>dragging() ? null : [state.value, ...editor.selectedIds.value], ()=>{
    if (cursor.value >= 0) record()
  }, {flush:'post'})

  function step(offset) {
    if (dragging() || !active() || cursor.value < 0) return
    record()
    const index = cursor.value + offset, entry = entries[index]
    if (!entry) return
    const saved = JSON.parse(entry.data)
    closePanels()
    if (saved.origin) {
      const {longitude,latitude} = saved.origin
      const current = fieldTrial.value
      if (current.originMode !== 'manual' || current.origin?.longitude !== longitude || current.origin?.latitude !== latitude)
        setFieldOrigin(longitude,latitude)
    } else if (fieldTrial.value.originMode === 'manual') restoreMapOrigin()
    editor.editNodes.value = saved.nodes
    editor.onSelectionChange(entry.selected)
    marker.value = saved.marker
    measure.measurementLines.value = saved.lines
    measure.selectedMeasurementId.value = null
    measure.resetTransient()
    locks.value = saved.locks
    ranges.value = saved.ranges
    cursor.value = index
    draw()
  }
  function shortcut(event) {
    if (!(event.ctrlKey || event.metaKey) || event.altKey || !active() || dragging()) return false
    if (editingFieldText(event)) return false
    const key = event.key.toLowerCase()
    if (key === 'a' && !event.shiftKey) {
      closePanels()
      editor.onSelectionChange(editor.editNodes.value.map(node=>node.node_id))
    } else if (key === 'z') step(event.shiftKey ? 1 : -1)
    else if (key === 'y' && !event.shiftKey) step(1)
    else return false
    event.preventDefault()
    return true
  }
  return {canUndo,canRedo,undo:()=>step(-1),redo:()=>step(1),shortcut}
}
