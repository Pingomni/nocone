package configbackup

import "strings"

// maxDiffCells limits the comparison table, which uses memory in proportion to it. Unchanged lines at
// the start and end don't count, so only a nearly total rewrite of a huge configuration goes over.
const maxDiffCells = 4_000_000

const contextLines = 3

// Diff compares two texts line by line. Each line of the result starts with "+", "-" or a space,
// and "@@" separates changes that are far apart. ok is false if they're too different to compare,
// though the counts are still right about the sizes involved.
func Diff(before, after string) (text string, added, removed int, ok bool) {
	a, b := splitLines(before), splitLines(after)
	start := 0
	for start < len(a) && start < len(b) && a[start] == b[start] {
		start++
	}
	endA, endB := len(a), len(b)
	for endA > start && endB > start && a[endA-1] == b[endB-1] {
		endA--
		endB--
	}
	midA, midB := a[start:endA], b[start:endB]
	if len(midA)*len(midB) > maxDiffCells {
		return "", len(midB), len(midA), false
	}
	type line struct {
		op   byte
		text string
	}
	var script []line
	for _, l := range a[:start] {
		script = append(script, line{' ', l})
	}
	// Longest common subsequence, filled from the end so that it can be walked from the start.
	width := len(midB) + 1
	table := make([]int32, (len(midA)+1)*width)
	for i := len(midA) - 1; i >= 0; i-- {
		for j := len(midB) - 1; j >= 0; j-- {
			switch {
			case midA[i] == midB[j]:
				table[i*width+j] = table[(i+1)*width+j+1] + 1
			case table[(i+1)*width+j] >= table[i*width+j+1]:
				table[i*width+j] = table[(i+1)*width+j]
			default:
				table[i*width+j] = table[i*width+j+1]
			}
		}
	}
	i, j := 0, 0
	for i < len(midA) || j < len(midB) {
		switch {
		case i < len(midA) && j < len(midB) && midA[i] == midB[j]:
			script = append(script, line{' ', midA[i]})
			i++
			j++
		case j == len(midB) || (i < len(midA) && table[(i+1)*width+j] >= table[i*width+j+1]):
			script = append(script, line{'-', midA[i]})
			removed++
			i++
		default:
			script = append(script, line{'+', midB[j]})
			added++
			j++
		}
	}
	for _, l := range a[endA:] {
		script = append(script, line{' ', l})
	}

	// Only changes and the lines around them are worth showing.
	keep := make([]bool, len(script))
	for n, l := range script {
		if l.op == ' ' {
			continue
		}
		for k := max(0, n-contextLines); k <= min(len(script)-1, n+contextLines); k++ {
			keep[k] = true
		}
	}
	var out strings.Builder
	gap := false
	for n, l := range script {
		if !keep[n] {
			gap = true
			continue
		}
		if gap && out.Len() > 0 {
			out.WriteString("@@\n")
		}
		gap = false
		out.WriteByte(l.op)
		out.WriteString(l.text)
		out.WriteByte('\n')
	}
	return out.String(), added, removed, true
}

func splitLines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}
