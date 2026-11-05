import { useEffect, useRef, useState } from 'react'
import { UPlotChart } from '../charts/UPlotChart'
import { api } from '../lib/api'
import { bits } from '../lib/format'
import { dataSize, packetRate } from '../lib/ports'
import type { Port, RangeResult } from '../lib/types'

const INTERVALS = [1, 2, 5, 10, 15, 30, 60]
const WINDOW_SECONDS = 480
// Someone who walks away shouldn't keep asking a router about its port for days.
const AUTO_PAUSE_MINUTES = 15

interface Reading {
  at: string
  in_octets: number
  out_octets: number
  in_packets: number
  out_packets: number
  oper_up: boolean
}

interface Point {
  t: number
  in: number | null
  out: number | null
  inPps: number | null
  outPps: number | null
}

// A counter that went backwards wrapped or restarted, so that gap has no honest rate.
const rate = (now: number, before: number, seconds: number) => (now >= before && seconds > 0 ? (now - before) / seconds : null)

export function LivePort({ deviceId, port }: { deviceId: string; port: Port }) {
  const [interval, setIntervalSeconds] = useState(2)
  const [unit, setUnit] = useState<'bits' | 'bytes'>('bits')
  const [running, setRunning] = useState(true)
  const [points, setPoints] = useState<Point[]>([])
  const [problem, setProblem] = useState('')
  const [fatal, setFatal] = useState(false)
  const [operUp, setOperUp] = useState(port.oper_up)
  const previous = useRef<Reading | null>(null)
  const started = useRef(Date.now())

  useEffect(() => {
    if (!running) return
    started.current = Date.now()
    let stopped = false
    let timer = 0
    async function tick() {
      if (stopped) return
      if (Date.now() - started.current > AUTO_PAUSE_MINUTES * 60_000) {
        setRunning(false)
        setProblem(`Paused after ${AUTO_PAUSE_MINUTES} minutes, to spare the device.`)
        return
      }
      // A hidden tab has nobody to show this to.
      if (!document.hidden) {
        try {
          const reading = await api.get<Reading>(`/devices/${deviceId}/ports/${port.id}/live`)
          if (stopped) return
          setProblem('')
          setOperUp(reading.oper_up)
          const before = previous.current
          if (before && before.at !== reading.at) {
            const at = new Date(reading.at).getTime() / 1000
            const seconds = at - new Date(before.at).getTime() / 1000
            const inRate = rate(reading.in_octets, before.in_octets, seconds)
            const outRate = rate(reading.out_octets, before.out_octets, seconds)
            const point: Point = {
              t: Math.round(at),
              in: inRate == null ? null : inRate * 8,
              out: outRate == null ? null : outRate * 8,
              inPps: rate(reading.in_packets, before.in_packets, seconds),
              outPps: rate(reading.out_packets, before.out_packets, seconds),
            }
            setPoints(list => [...list.filter(p => p.t > point.t - WINDOW_SECONDS && p.t !== point.t), point])
          }
          previous.current = reading
        } catch (e) {
          if (stopped) return
          const status = (e as { status?: number }).status
          setProblem(e instanceof Error ? e.message : "Couldn't read the port.")
          // These won't get better by asking again.
          if (status === 409 || status === 404) {
            setFatal(true)
            setRunning(false)
            return
          }
          previous.current = null
        }
      }
      timer = window.setTimeout(tick, interval * 1000)
    }
    void tick()
    return () => {
      stopped = true
      window.clearTimeout(timer)
    }
  }, [running, interval, deviceId, port.id])

  const last = points[points.length - 1]
  const scale = unit === 'bits' ? 1 : 1 / 8
  const format = (v: number) => (unit === 'bits' ? bits(v) : `${dataSize(v)}/s`)
  const data: RangeResult = {
    times: points.map(p => p.t),
    series: [
      { name: 'In', values: points.map(p => (p.in == null ? null : p.in * scale)) },
      { name: 'Out', values: points.map(p => (p.out == null ? null : p.out * scale)) },
    ],
  }
  return (
    <>
      <div className="live-controls">
        <div className="segmented" role="group" aria-label="Read every">
          {INTERVALS.map(seconds => <button type="button" key={seconds} aria-pressed={interval === seconds} onClick={() => setIntervalSeconds(seconds)}>{seconds} s</button>)}
        </div>
        <div className="segmented" role="group" aria-label="Show as">
          <button type="button" aria-pressed={unit === 'bits'} onClick={() => setUnit('bits')}>Bits/s</button>
          <button type="button" aria-pressed={unit === 'bytes'} onClick={() => setUnit('bytes')}>Bytes/s</button>
        </div>
        <button type="button" className="btn small" disabled={fatal} onClick={() => { previous.current = null; setProblem(''); setRunning(!running) }}>{running ? 'Pause' : 'Resume'}</button>
        <span className={`live-state${running ? ' on' : ''}`} role="status">{running ? `Live, every ${interval} s` : 'Paused'}</span>
      </div>
      {problem && <div className={fatal ? 'notice' : 'warn'} role="status" style={{ marginBottom: 12 }}>{problem}</div>}
      <section className="panel">
        <div className="live-readout">
          <div><span className="live-label"><i className="in" />In</span><strong>{last?.in == null ? '–' : format(last.in * scale)}</strong><small>{last?.inPps == null ? '–' : packetRate(last.inPps)}</small></div>
          <div><span className="live-label"><i className="out" />Out</span><strong>{last?.out == null ? '–' : format(last.out * scale)}</strong><small>{last?.outPps == null ? '–' : packetRate(last.outPps)}</small></div>
          <div className="live-port"><strong>{port.name}</strong><small>{operUp ? 'Link up' : 'Link down'}{port.alias ? ` · ${port.alias}` : ''}</small><small>Last {WINDOW_SECONDS / 60} minutes. Nothing is stored.</small></div>
        </div>
        <div className="chart live-chart"><UPlotChart data={data} colors={['--series-1', '--series-2']} fmt={format} area label={`Traffic on ${port.name}`} bare history={{ src: `/devices/${deviceId}/metrics?kind=traffic&port=${port.id}`, mirror: true }} /></div>
      </section>
    </>
  )
}
