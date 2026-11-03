// Every field as it's stored, for checking what the device really reported.
export function FieldTable({ fields }: { fields: Record<string, unknown> }) {
  return (
    <div className="tbl">
      <table className="field-table">
        <thead><tr><th>Field</th><th>Value</th></tr></thead>
        <tbody>
          {Object.entries(fields).map(([key, value]) => (
            <tr key={key}>
              <th scope="row" className="mono">{key}</th>
              <td className="mono">{value == null || value === '' ? <span className="dim">Empty</span> : typeof value === 'object' ? JSON.stringify(value) : String(value)}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}
