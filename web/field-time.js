// Format device timestamps for the field UI. Protocol timestamps stay in UTC.
export function fieldTime(value) {
  const ms=Date.parse(value)
  return Number.isFinite(ms) ? new Date(ms+8*3600000).toISOString().replace('T',' ').replace('Z','') : '—'
}
