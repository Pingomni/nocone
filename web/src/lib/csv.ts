// One CSV cell, quoted. Text that a spreadsheet would run as a formula (starting with = + - @,
// a tab or a carriage return) gets a leading apostrophe, so device names and descriptions stay
// text. Numbers are written as they are.
export function csvCell(value: string | number | null | undefined): string {
  if (value == null) return '""'
  if (typeof value === 'number') return String(value)
  const text = /^[=+\-@\t\r]/.test(value) ? `'${value}` : value
  return `"${text.replaceAll('"', '""')}"`
}

export const csvRow = (cells: (string | number | null | undefined)[]) => cells.map(csvCell).join(',')
