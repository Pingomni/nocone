export interface TipRow {
  name: string
  value: string
  color: string
}

function el(): HTMLElement {
  let tip = document.getElementById('tip')
  if (!tip) {
    tip = document.createElement('div')
    tip.id = 'tip'
    document.body.append(tip)
  }
  return tip
}

export function showTip(title: string, rows: TipRow[], x: number, y: number) {
  const tip = el()
  tip.replaceChildren()
  const head = document.createElement('b')
  head.textContent = title
  tip.append(head)
  for (const row of rows) {
    const line = document.createElement('div')
    const dot = document.createElement('i')
    dot.style.background = row.color
    const value = document.createElement('span')
    value.textContent = row.value
    line.append(dot, row.name, value)
    tip.append(line)
  }
  tip.style.display = 'block'
  const w = tip.offsetWidth
  const h = tip.offsetHeight
  tip.style.left = `${Math.max(8, Math.min(innerWidth - w - 8, x + 14))}px`
  tip.style.top = `${Math.max(8, Math.min(innerHeight - h - 8, y - h - 10))}px`
}

export function hideTip() {
  el().style.display = 'none'
}
