export const RANGES = ['1h', '6h', '24h', '7d', '30d'] as const
export type Range = (typeof RANGES)[number]

export function RangeSelect({ value, onChange }: { value: Range; onChange: (r: Range) => void }) {
  return (
    <div className="seg" role="group" aria-label="Time range">
      {RANGES.map(r => <button key={r} aria-pressed={r === value} onClick={() => onChange(r)}>{r}</button>)}
    </div>
  )
}
