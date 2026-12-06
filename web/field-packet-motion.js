export const motionMs = 2300

export function drawFieldEmission(ctx, center, progress, color) {
  ctx.save()
  ctx.strokeStyle = color
  ctx.lineWidth = 2
  for (const offset of [0, 0.24]) {
    const phase = (progress - offset) / (1 - offset)
    if (phase < 0 || phase >= 1) continue
    ctx.globalAlpha = 0.85 * (1 - phase)
    ctx.beginPath()
    ctx.arc(center.x, center.y, 14 + 66 * phase, 0, Math.PI * 2)
    ctx.stroke()
  }
  ctx.restore()
}
