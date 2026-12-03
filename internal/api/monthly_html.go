package api

import (
	"fmt"
	"html/template"
	"io"
	"math"
	"strings"
	"time"
)

// The monthly report's page. Everything it shows is in the one file: its styles are inline and its
// charts are drawn as SVG here, so it opens the same from a mailbox as from the server, and prints
// with a device to a page.

func monthlyPercent(v *float64) string {
	if v == nil {
		return "–"
	}
	switch {
	case *v >= 99.9995:
		return "100%"
	case *v >= 99:
		return fmt.Sprintf("%.3f%%", *v)
	}
	return fmt.Sprintf("%.2f%%", *v)
}

func monthlyDuration(d time.Duration) string {
	if d < time.Minute {
		return "none"
	}
	days, hours, minutes := int(d.Hours())/24, int(d.Hours())%24, int(d.Minutes())%60
	switch {
	case days > 0:
		return fmt.Sprintf("%d d %d h", days, hours)
	case hours > 0:
		return fmt.Sprintf("%d h %d min", hours, minutes)
	}
	return fmt.Sprintf("%d min", minutes)
}

func monthlyBytes(v float64) string {
	units := []string{"B", "KB", "MB", "GB", "TB", "PB"}
	i := 0
	for v >= 1000 && i < len(units)-1 {
		v /= 1000
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%.0f B", v)
	}
	return fmt.Sprintf("%.1f %s", v, units[i])
}

func monthlyRate(bps float64) string {
	units := []string{"bps", "kbps", "Mbps", "Gbps"}
	i := 0
	for bps >= 1000 && i < len(units)-1 {
		bps /= 1000
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%.0f bps", bps)
	}
	return fmt.Sprintf("%.1f %s", bps, units[i])
}

func monthlyNumber(v *float64) string {
	if v == nil {
		return "–"
	}
	a := math.Abs(*v)
	switch {
	case a >= 100 || a == math.Trunc(a):
		return fmt.Sprintf("%.0f", *v)
	case a >= 10:
		return fmt.Sprintf("%.1f", *v)
	}
	return fmt.Sprintf("%.2f", *v)
}

// dayClass grades a day by how much of it the device answered.
func dayClass(up *float64) string {
	switch {
	case up == nil:
		return "none"
	case *up >= 0.999:
		return "good"
	case *up >= 0.99:
		return "warning"
	case *up >= 0.9:
		return "serious"
	}
	return "critical"
}

const chartWidth = 760

// availabilityStrip draws a cell for each day of the month.
func availabilityStrip(rep *monthlyReport, md *monthlyDevice) template.HTML {
	n := len(rep.Days)
	if n == 0 {
		return ""
	}
	const gap = 2.0
	cell := (chartWidth - gap*float64(n-1)) / float64(n)
	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="chart" viewBox="0 0 %d 44" role="img" aria-label="Availability for each day">`, chartWidth)
	for i, day := range rep.Days {
		x := float64(i) * (cell + gap)
		label := "nothing recorded"
		if md.DayUp[i] != nil {
			share := *md.DayUp[i] * 100
			label = monthlyPercent(&share)
		}
		fmt.Fprintf(&b, `<rect class="day %s" x="%.1f" y="0" width="%.1f" height="24" rx="2"><title>%s: %s</title></rect>`, dayClass(md.DayUp[i]), x, cell, day.Format("2 January"), label)
		if day.Day() == 1 || day.Day()%5 == 0 {
			fmt.Fprintf(&b, `<text class="tick" x="%.1f" y="38" text-anchor="middle">%d</text>`, x+cell/2, day.Day())
		}
	}
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

// niceCeiling rounds a chart's top up to a figure that reads well.
func niceCeiling(v float64) float64 {
	if v <= 0 {
		return 1
	}
	power := math.Pow(10, math.Floor(math.Log10(v)))
	for _, step := range []float64{1, 2, 2.5, 5, 10} {
		if v <= step*power {
			return step * power
		}
	}
	return 10 * power
}

// dayChart draws a value for each day, as a line or as bars. It gives nothing when no day has one.
func dayChart(rep *monthlyReport, values []*float64, top float64, bars bool, format func(float64) string, what string) template.HTML {
	n := len(rep.Days)
	highest, any := 0.0, false
	for _, v := range values {
		if v != nil {
			any = true
			highest = math.Max(highest, *v)
		}
	}
	if !any || n == 0 {
		return ""
	}
	if top <= 0 {
		top = niceCeiling(highest)
	}
	const left, height, base = 56.0, 96.0, 84.0
	plot := chartWidth - left
	slot := plot / float64(n)
	y := func(v float64) float64 { return base - math.Min(v/top, 1)*(base-8) }
	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="chart" viewBox="0 0 %d %.0f" role="img" aria-label="%s for each day">`, chartWidth, height+14, template.HTMLEscapeString(what))
	for _, mark := range []float64{0, 0.5, 1} {
		fmt.Fprintf(&b, `<line class="grid" x1="%.0f" x2="%d" y1="%.1f" y2="%.1f"/><text class="tick" x="%.0f" y="%.1f" text-anchor="end">%s</text>`,
			left, chartWidth, y(top*mark), y(top*mark), left-6, y(top*mark)+3.5, template.HTMLEscapeString(format(top*mark)))
	}
	var path strings.Builder
	drawing := false
	for i, v := range values {
		day := rep.Days[i]
		x := left + slot*float64(i)
		if day.Day() == 1 || day.Day()%5 == 0 {
			fmt.Fprintf(&b, `<text class="tick" x="%.1f" y="%.0f" text-anchor="middle">%d</text>`, x+slot/2, height+8, day.Day())
		}
		if v == nil {
			drawing = false
			continue
		}
		title := fmt.Sprintf("<title>%s: %s</title>", day.Format("2 January"), template.HTMLEscapeString(format(*v)))
		if bars {
			h := math.Max(base-y(*v), 1)
			fmt.Fprintf(&b, `<rect class="bar" x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="2">%s</rect>`, x+1, base-h, slot-2, h, title)
			continue
		}
		command := "L"
		if !drawing {
			command = "M"
		}
		fmt.Fprintf(&path, "%s%.1f %.1f ", command, x+slot/2, y(*v))
		drawing = true
		fmt.Fprintf(&b, `<circle class="dot" cx="%.1f" cy="%.1f" r="2.5">%s</circle>`, x+slot/2, y(*v), title)
	}
	if path.Len() > 0 {
		fmt.Fprintf(&b, `<path class="line" d="%s"/>`, strings.TrimSpace(path.String()))
	}
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

var monthlyFuncs = template.FuncMap{
	"percent":  monthlyPercent,
	"duration": monthlyDuration,
	"bytes":    monthlyBytes,
	"bytesPtr": func(v *float64) string {
		if v == nil {
			return "–"
		}
		return monthlyBytes(*v)
	},
	"rate":   monthlyRate,
	"number": monthlyNumber,
	"ms": func(v *float64) string {
		if v == nil {
			return "–"
		}
		return fmt.Sprintf("%.1f ms", *v)
	},
	"pct1": func(v *float64) string {
		if v == nil {
			return "–"
		}
		return fmt.Sprintf("%.1f%%", *v)
	},
	"whole": func(v float64) string { return fmt.Sprintf("%.0f", v) },
	"speed": func(bps int64) string {
		if bps <= 0 {
			return "–"
		}
		return monthlyRate(float64(bps))
	},
	"uptime": func(seconds int64) string {
		if seconds <= 0 {
			return "–"
		}
		return monthlyDuration(time.Duration(seconds) * time.Second)
	},
	"first": func(values ...string) string {
		for _, v := range values {
			if strings.TrimSpace(v) != "" {
				return v
			}
		}
		return "–"
	},
	"status": func(status string) string {
		switch status {
		case "up":
			return "Up"
		case "down":
			return "Down"
		case "snmp_down":
			return "Answers ping, not SNMP"
		}
		return "Not polled yet"
	},
	"sum": func(a, b *float64) *float64 {
		if a == nil && b == nil {
			return nil
		}
		total := 0.0
		if a != nil {
			total += *a
		}
		if b != nil {
			total += *b
		}
		return &total
	},
}

// monthlyView is what the page is drawn from.
type monthlyView struct {
	*monthlyReport
	Up, Down                   int
	MeanAvailability           *float64
	TotalDowntime              time.Duration
	TotalOutages, TotalAlerts  int
	TotalProblems, TotalFaults int
}

func (v monthlyView) When(t any) string {
	switch t := t.(type) {
	case time.Time:
		return t.In(v.Zone).Format("2 Jan 15:04")
	case *time.Time:
		if t != nil {
			return t.In(v.Zone).Format("2 Jan 15:04")
		}
	}
	return "–"
}

func (v monthlyView) Day(t any) string {
	switch t := t.(type) {
	case time.Time:
		return t.In(v.Zone).Format("2 January 2006")
	case *time.Time:
		if t != nil {
			return t.In(v.Zone).Format("2 January")
		}
	}
	return "–"
}

func (v monthlyView) Until(t *time.Time) string {
	if t == nil {
		return "still open"
	}
	return v.When(*t)
}

func (v monthlyView) Lasted(start time.Time, end *time.Time) string {
	stop := v.End
	if end != nil {
		stop = *end
	}
	if stop.Sub(start) < time.Minute {
		return "under a minute"
	}
	return monthlyDuration(stop.Sub(start))
}

func (v monthlyView) OutageLength(o monthlyOutage) string {
	if o.End.Sub(o.Start) < time.Minute {
		return "under a minute"
	}
	return monthlyDuration(o.End.Sub(o.Start))
}

func (v monthlyView) Strip(md *monthlyDevice) template.HTML {
	return availabilityStrip(v.monthlyReport, md)
}

func (v monthlyView) CPUChart(md *monthlyDevice) template.HTML {
	return dayChart(v.monthlyReport, md.DayCPU, 100, false, func(x float64) string { return fmt.Sprintf("%.0f%%", x) }, "Highest processor load")
}

func (v monthlyView) TrafficChart(md *monthlyDevice) template.HTML {
	return dayChart(v.monthlyReport, md.DayBytes, 0, true, monthlyBytes, "Traffic")
}

func (v monthlyView) Period() string {
	last := v.End.Add(-time.Second).In(v.Zone)
	if v.Partial {
		return fmt.Sprintf("%s to %s, month in progress", v.Start.Format("2 January"), last.Format("2 January 2006 15:04"))
	}
	return fmt.Sprintf("%s to %s", v.Start.Format("2 January"), last.Format("2 January 2006"))
}

func renderMonthly(w io.Writer, rep *monthlyReport) error {
	view := monthlyView{monthlyReport: rep}
	sum, counted := 0.0, 0
	for _, md := range rep.Devices {
		if md.Device.Status == "up" {
			view.Up++
		} else if md.Device.Status == "down" {
			view.Down++
		}
		if md.Availability != nil {
			sum += *md.Availability
			counted++
		}
		view.TotalDowntime += md.Downtime
		view.TotalOutages += len(md.Outages)
		view.TotalAlerts += md.AlertCount
		view.TotalProblems += md.ProblemCount
		view.TotalFaults += len(md.Faults)
	}
	if counted > 0 {
		mean := sum / float64(counted)
		view.MeanAvailability = &mean
	}
	return monthlyTemplate.Execute(w, view)
}

var monthlyTemplate = template.Must(template.New("monthly").Funcs(monthlyFuncs).Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Brand}} monthly report, {{.Month.Format "January 2006"}}</title>
<style>
:root { --ink: #18212d; --soft: #566273; --rule: #d6dce5; --band: #f3f5f8; --mark: #1f6f8b; --good: #2f9e6b; --warning: #d6a019; --serious: #de7330; --critical: #c63b3b; --none: #e2e6ec; }
* { box-sizing: border-box; }
html { background: #e9ecf1; }
body { margin: 0; font: 13px/1.5 "Segoe UI", "Helvetica Neue", Helvetica, Arial, sans-serif; color: var(--ink); font-variant-numeric: tabular-nums; }
.sheet { background: #fff; max-width: 880px; margin: 24px auto; padding: 44px 52px 40px; box-shadow: 0 1px 4px rgba(24, 33, 45, .12); }
h1 { font-size: 30px; line-height: 1.15; font-weight: 600; margin: 0; letter-spacing: -.01em; }
h2 { font-size: 22px; line-height: 1.2; font-weight: 600; margin: 0; }
h3 { font-size: 13px; font-weight: 600; margin: 26px 0 8px; padding-bottom: 5px; border-bottom: 2px solid var(--ink); }
p { margin: 0; }
a { color: inherit; text-decoration: none; border-bottom: 1px solid var(--rule); }
.lead { color: var(--soft); margin-top: 6px; }
.brand { display: flex; align-items: center; gap: 10px; font-weight: 600; color: var(--mark); margin-bottom: 28px; }
.brand img, .brand svg { height: 34px; width: auto; max-width: 180px; flex: none; object-fit: contain; }
.figures { display: grid; grid-template-columns: repeat(4, 1fr); gap: 0; margin: 22px 0 4px; border-top: 1px solid var(--rule); border-left: 1px solid var(--rule); }
.figure { padding: 10px 12px 11px; border-right: 1px solid var(--rule); border-bottom: 1px solid var(--rule); }
.figure b { display: block; font-size: 19px; font-weight: 600; line-height: 1.25; }
.figure span { color: var(--soft); font-size: 12px; }
.figure small { display: block; color: var(--soft); font-size: 11.5px; }
dl.facts { display: grid; grid-template-columns: repeat(3, 1fr); gap: 6px 24px; margin: 16px 0 0; }
dl.facts div { min-width: 0; }
dl.facts dt { color: var(--soft); font-size: 11.5px; }
dl.facts dd { margin: 0; overflow-wrap: anywhere; }
table { width: 100%; border-collapse: collapse; font-size: 12px; }
th { text-align: left; font-weight: 600; color: var(--soft); padding: 5px 8px 5px 0; border-bottom: 1px solid var(--rule); white-space: nowrap; }
td { padding: 5px 8px 5px 0; border-bottom: 1px solid var(--band); vertical-align: top; overflow-wrap: anywhere; }
th.n, td.n { text-align: right; padding-right: 0; padding-left: 8px; white-space: nowrap; }
tr { break-inside: avoid; }
td.group { font-weight: 600; background: var(--band); padding-left: 8px; }
.note { color: var(--soft); font-size: 12px; margin-top: 6px; }
.none { color: var(--soft); }
.tag { display: inline-block; min-width: 62px; padding: 0 7px; border-radius: 3px; font-size: 11.5px; font-weight: 600; color: #fff; text-align: center; }
.tag.critical { background: var(--critical); } .tag.serious { background: var(--serious); } .tag.warning { background: var(--warning); color: #2b2100; } .tag.good, .tag.ok { background: var(--good); } .tag.info { background: var(--soft); }
.chart { display: block; width: 100%; height: auto; margin-top: 4px; }
.chart .tick { font-size: 10px; fill: var(--soft); }
.chart .grid { stroke: var(--rule); stroke-width: 1; }
.chart .line { fill: none; stroke: var(--mark); stroke-width: 2; stroke-linejoin: round; stroke-linecap: round; }
.chart .dot, .chart .bar { fill: var(--mark); }
.day.good { fill: var(--good); } .day.warning { fill: var(--warning); } .day.serious { fill: var(--serious); } .day.critical { fill: var(--critical); } .day.none { fill: var(--none); }
.key { display: flex; flex-wrap: wrap; gap: 4px 16px; color: var(--soft); font-size: 11.5px; margin-top: 2px; }
.key i { display: inline-block; width: 10px; height: 10px; border-radius: 2px; margin-right: 5px; vertical-align: -1px; }
.block { break-inside: avoid; }
.foot { margin-top: 30px; padding-top: 10px; border-top: 1px solid var(--rule); color: var(--soft); font-size: 11.5px; display: flex; justify-content: space-between; gap: 16px; }
@media (max-width: 700px) { .sheet { margin: 0; padding: 24px 18px; } .figures { grid-template-columns: repeat(2, 1fr); } dl.facts { grid-template-columns: repeat(2, 1fr); } .scroll { overflow-x: auto; } }
@page { size: A4; margin: 14mm 13mm; }
@media print {
  html { background: none; }
  body { font-size: 10.5px; }
  .sheet { max-width: none; margin: 0; padding: 0; box-shadow: none; break-before: page; }
  .sheet:first-of-type { break-before: auto; }
  .tag, .day, .chart .bar, .chart .dot, td.group { -webkit-print-color-adjust: exact; print-color-adjust: exact; }
}
</style>
</head>
<body>
{{$v := .}}
<section class="sheet">
  <p class="brand">{{if .Logo}}<img src="{{.Logo}}" alt="">{{else}}<svg viewBox="0 0 64 64" aria-hidden="true"><circle cx="30" cy="32" r="19" fill="none" stroke="#1D2530" stroke-opacity=".35" stroke-width="5"/><path d="M4 33H17L23 22L31 44L37 33H48" fill="none" stroke="#1D2530" stroke-width="5" stroke-linecap="round" stroke-linejoin="round"/><circle cx="54" cy="33" r="5" fill="#0D9488"/></svg>{{end}}<span>{{.Brand}}</span></p>
  <h1>Monthly report, {{.Month.Format "January 2006"}}</h1>
  <p class="lead">{{.Period}}. Times are in {{.Zone}}.</p>
  {{if .NoMetrics}}<p class="note">Graph history could not be read when this report was made, so availability, load and traffic figures are missing.</p>{{end}}
  {{if gt (len .Devices) 1}}
  <div class="figures">
    <div class="figure"><b>{{len .Devices}}</b><span>devices</span><small>{{.Up}} up now{{if .Down}}, {{.Down}} down{{end}}</small></div>
    <div class="figure"><b>{{percent .MeanAvailability}}</b><span>average availability</span></div>
    <div class="figure"><b>{{duration .TotalDowntime}}</b><span>downtime, all devices</span><small>{{.TotalOutages}} outages</small></div>
    <div class="figure"><b>{{.TotalAlerts}}</b><span>alerts</span><small>{{.TotalProblems}} problems, {{.TotalFaults}} faults now</small></div>
  </div>
  <h3>Devices</h3>
  <div class="scroll"><table>
    <tr><th>Device</th><th>Address</th><th>Make</th><th class="n">Availability</th><th class="n">Downtime</th><th class="n">Outages</th><th class="n">CPU avg</th><th class="n">CPU highest</th><th class="n">Traffic</th><th class="n">Alerts</th></tr>
    {{range $i, $d := .Devices}}<tr><td><a href="#device-{{$i}}">{{$d.Name}}</a>{{if $d.Since}}<br><span class="none">since {{$v.Day $d.Since}}</span>{{end}}</td><td>{{$d.Device.Host}}</td><td>{{first $d.Device.Vendor}}</td><td class="n">{{percent $d.Availability}}</td><td class="n">{{duration $d.Downtime}}</td><td class="n">{{len $d.Outages}}</td><td class="n">{{pct1 $d.CPUAvg}}</td><td class="n">{{pct1 $d.CPUMax}}</td><td class="n">{{bytesPtr (sum $d.InBytes $d.OutBytes)}}</td><td class="n">{{$d.AlertCount}}</td></tr>
    {{end}}
  </table></div>
  {{end}}
  {{if .Later}}
  <h3>Added after this month</h3>
  <p class="note" style="margin:0 0 6px">These devices were not monitored in {{.Month.Format "January 2006"}}, so they have no page here.</p>
  <table>
    <tr><th>Device</th><th>Address</th><th>Added</th></tr>
    {{range .Later}}<tr><td>{{.Name}}</td><td>{{.Host}}</td><td>{{$v.Day .Added}}</td></tr>{{end}}
  </table>
  {{end}}
  {{if gt (len .Devices) 1}}<div class="foot"><span>{{.Brand}} monthly report</span><span>Made {{.Made.Format "2 January 2006 15:04"}}</span></div>
</section>{{end}}

{{range $i, $d := .Devices}}
{{if gt (len $v.Devices) 1}}<section class="sheet" id="device-{{$i}}">{{end}}
  {{if gt (len $v.Devices) 1}}<p class="lead">{{$v.Month.Format "January 2006"}}</p>{{else}}<p style="margin-top:26px"></p>{{end}}
  <h2>{{$d.Name}}</h2>
  {{if $d.Since}}<p class="note">Monitored since {{$v.When $d.Since}}. The figures cover the time from then.</p>{{end}}
  <dl class="facts">
    <div><dt>Address</dt><dd>{{$d.Device.Host}}</dd></div>
    <div><dt>Make and model</dt><dd>{{first $d.Device.Vendor}}{{if $d.Device.Hardware}}, {{$d.Device.Hardware}}{{end}}</dd></div>
    <div><dt>Serial number</dt><dd>{{first $d.Device.Serial}}</dd></div>
    <div><dt>Software</dt><dd>{{first $d.Device.OS}}{{if $d.Device.OSVersion}} {{$d.Device.OSVersion}}{{end}}</dd></div>
    <div><dt>Location</dt><dd>{{first $d.Device.SysLocation}}</dd></div>
    <div><dt>Now</dt><dd>{{status $d.Device.Status}}{{if $d.Device.UptimeSec}}, running for {{uptime $d.Device.UptimeSec}}{{end}}</dd></div>
  </dl>

  <div class="figures">
    <div class="figure"><b>{{percent $d.Availability}}</b><span>availability</span></div>
    <div class="figure"><b>{{duration $d.Downtime}}</b><span>downtime</span><small>{{len $d.Outages}} outages, {{$d.Restarts}} restarts</small></div>
    <div class="figure"><b>{{ms $d.LatencyAvg}}</b><span>response time, average</span><small>95th {{ms $d.LatencyP95}}, highest {{ms $d.LatencyMax}}</small></div>
    <div class="figure"><b>{{pct1 $d.Loss}}</b><span>packet loss, average</span></div>
    <div class="figure"><b>{{pct1 $d.CPUAvg}}</b><span>processor, average</span><small>highest {{pct1 $d.CPUMax}}</small></div>
    <div class="figure"><b>{{bytesPtr $d.InBytes}}</b><span>received</span></div>
    <div class="figure"><b>{{bytesPtr $d.OutBytes}}</b><span>sent</span></div>
    <div class="figure"><b>{{$d.AlertCount}}</b><span>alerts</span><small>{{$d.ProblemCount}} problems</small></div>
  </div>

  <div class="block">
  <h3>Availability, day by day</h3>
  {{$v.Strip $d}}
  <p class="key"><span><i style="background:var(--good)"></i>99.9% or more</span><span><i style="background:var(--warning)"></i>99% to 99.9%</span><span><i style="background:var(--serious)"></i>90% to 99%</span><span><i style="background:var(--critical)"></i>under 90%</span><span><i style="background:var(--none)"></i>nothing recorded</span></p>
  </div>

  <div class="block">
  <h3>Outages</h3>
  {{if $d.Outages}}<table>
    <tr><th>Went down</th><th>Came back</th><th class="n">Lasted</th></tr>
    {{range $d.Outages}}<tr><td>{{$v.When .Start}}</td><td>{{if .Open}}still down{{else}}{{$v.When .End}}{{end}}</td><td class="n">{{$v.OutageLength .}}</td></tr>{{end}}
  </table>{{else}}<p class="none">The device did not stop answering this month.</p>{{end}}
  </div>

  {{with $v.CPUChart $d}}<div class="block"><h3>Processor load, highest each day</h3>{{.}}</div>{{end}}
  {{with $v.TrafficChart $d}}<div class="block"><h3>Traffic each day, all ports, both directions</h3>{{.}}</div>{{end}}

  {{if $d.Faults}}<div class="block">
  <h3>Faults now</h3>
  <table>{{range $d.Faults}}<tr><td style="width:80px"><span class="tag {{.State}}">{{.State}}</span></td><td>{{.Name}}</td><td>{{.Unit}}</td></tr>{{end}}</table>
  </div>{{end}}

  {{if $d.Tunnels}}<div class="block">
  <h3>VPN tunnels</h3>
  <p>{{$d.Tunnels}} site-to-site tunnels, {{if $d.TunnelsDown}}{{$d.TunnelsDown}} down now{{else}}all up now{{end}}.</p>
  {{if $d.TunnelsDownNames}}<p class="note">Down: {{range $n, $name := $d.TunnelsDownNames}}{{if $n}}, {{end}}{{$name}}{{end}}{{if gt $d.TunnelsDown (len $d.TunnelsDownNames)}} and more{{end}}</p>{{end}}
  </div>{{end}}

  {{if $d.Readings}}
  <h3>Health readings</h3>
  <div class="scroll"><table>
    <tr><th>Reading</th><th class="n">Lowest</th><th class="n">Average</th><th class="n">Highest</th><th class="n">Now</th><th>Unit</th></tr>
    {{$group := ""}}
    {{range $d.Readings}}{{if ne .Group $group}}{{$group = .Group}}<tr><td class="group" colspan="6">{{.Group}}</td></tr>{{end}}
    <tr><td>{{.Name}}</td><td class="n">{{number .Min}}</td><td class="n">{{number .Avg}}</td><td class="n">{{number .Max}}</td><td class="n">{{number .Now}}</td><td>{{.Unit}}</td></tr>{{end}}
  </table></div>
  {{if $d.ReadingsHidden}}<p class="note">{{$d.ReadingsHidden}} more readings are on the device's page.</p>{{end}}
  {{end}}

  {{if $d.PortsTotal}}
  <h3>Ports</h3>
  <p class="note" style="margin:0 0 6px">{{$d.PortsTotal}} ports, {{$d.PortsUp}} up now.{{if $d.Ports}} The busiest are listed, with any that had errors.{{end}}</p>
  {{if $d.Ports}}<div class="scroll"><table>
    <tr><th>Port</th><th class="n">Speed</th><th class="n">Received</th><th class="n">Sent</th><th class="n">Peak in</th><th class="n">Peak out</th><th class="n">95th in</th><th class="n">95th out</th><th class="n">Peak use</th><th class="n">Errors</th><th class="n">Discards</th></tr>
    {{range $d.Ports}}<tr><td>{{.Name}}{{if .Alias}}<br><span class="none">{{.Alias}}</span>{{end}}</td><td class="n">{{speed .SpeedBps}}</td><td class="n">{{bytes .InBytes}}</td><td class="n">{{bytes .OutBytes}}</td><td class="n">{{rate .InPeak}}</td><td class="n">{{rate .OutPeak}}</td><td class="n">{{rate .In95}}</td><td class="n">{{rate .Out95}}</td><td class="n">{{pct1 .PeakUse}}</td><td class="n">{{whole .Errors}}</td><td class="n">{{whole .Discards}}</td></tr>{{end}}
  </table></div>
  {{if $d.PortsHidden}}<p class="note">{{$d.PortsHidden}} more ports carried traffic.</p>{{end}}
  {{else}}<p class="none">No port traffic was recorded this month.</p>{{end}}
  {{end}}

  <h3>Alerts</h3>
  {{if $d.Alerts}}<table>
    <tr><th style="width:80px">Severity</th><th>Alert</th><th>Started</th><th>Ended</th><th class="n">Lasted</th></tr>
    {{range $d.Alerts}}<tr><td><span class="tag {{.Severity}}">{{.Severity}}</span></td><td>{{.Text}}</td><td>{{$v.When .Start}}</td><td>{{$v.Until .End}}</td><td class="n">{{$v.Lasted .Start .End}}</td></tr>{{end}}
  </table>
  {{if $d.AlertsHidden}}<p class="note">{{$d.AlertsHidden}} more alerts are not listed.</p>{{end}}
  {{else}}<p class="none">No alerts this month.</p>{{end}}

  {{if $d.Problems}}
  <h3>Problems found</h3>
  <table>
    <tr><th style="width:80px">Severity</th><th>Problem</th><th>Started</th><th>Ended</th><th class="n">Lasted</th></tr>
    {{range $d.Problems}}<tr><td><span class="tag {{.Severity}}">{{.Severity}}</span></td><td>{{.Text}}</td><td>{{$v.When .Start}}</td><td>{{$v.Until .End}}</td><td class="n">{{$v.Lasted .Start .End}}</td></tr>{{end}}
  </table>
  {{if $d.ProblemsHidden}}<p class="note">{{$d.ProblemsHidden}} more problems are not listed.</p>{{end}}
  {{end}}

  <h3>Changes and events</h3>
  {{if $d.Changes}}<table>
    <tr><th style="width:110px">When</th><th>What happened</th></tr>
    {{range $d.Changes}}<tr><td>{{$v.When .At}}</td><td>{{.Text}}</td></tr>{{end}}
  </table>
  {{if $d.ChangesHidden}}<p class="note">{{$d.ChangesHidden}} more are in the device's event list.</p>{{end}}
  {{else}}<p class="none">No restarts, configuration or hardware changes were recorded.</p>{{end}}
  {{if index $d.EventCounts "port"}}<p class="note">Port events (links going up or down, speed changes): {{index $d.EventCounts "port"}}.</p>{{end}}

  <div class="foot"><span>{{$v.Brand}} monthly report, {{$d.Name}}</span><span>Made {{$v.Made.Format "2 January 2006 15:04"}}</span></div>
{{if gt (len $v.Devices) 1}}</section>{{end}}
{{end}}
{{if eq (len .Devices) 1}}</section>{{end}}
</body>
</html>
`))
