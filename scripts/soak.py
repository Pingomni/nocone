#!/usr/bin/env python3
"""Runs NOCOne for a long time against simulators, and records whether anything grows or breaks.

  SOAK_DATABASE_URL=... soak.py start WORKDIR BINARY SIM VM_BINARY DAYS   (leaves it running; survives logout, not a reboot)
  soak.py report WORKDIR

It has its own metric store, simulators and ports. SOAK_DATABASE_URL must name an empty database.
Only a full run counts, and only the report's verdict says whether it passed.
"""
import base64, csv, datetime, http.cookiejar, json, os, pathlib, secrets, shutil, signal, subprocess, sys, time, urllib.request

LISTEN, VMPORT, SIMPORT, DEVICES = 18081, 18429, 19000, 500
MIN_FREE_BYTES = 500 << 20
FIELDS = ['time', 'hours', 'server_rss_mb', 'server_fds', 'server_threads', 'server_cpu_seconds', 'sim_rss_mb', 'vm_rss_mb', 'vm_disk_mb', 'devices', 'up', 'late_polls', 'api_ms', 'errors_in_log', 'server_restarts']


def rss(pid):
    for line in open(f'/proc/{pid}/status'):
        if line.startswith('VmRSS'):
            return int(line.split()[1]) // 1024
    return 0


def alive(p):
    return p.poll() is None


def disk_mb(path):
    total = 0
    for root, _, files in os.walk(path):
        for f in files:
            try:
                total += os.path.getsize(os.path.join(root, f))
            except OSError:
                pass
    return total // (1 << 20)


def start(work, binary, sim, vm, database, days):
    work = pathlib.Path(work)
    if (work / 'soak.csv').exists():
        sys.exit(f'{work} already has a run. Use a new directory.')
    work.mkdir(parents=True, exist_ok=True)
    (work / 'key').write_text(base64.b64encode(secrets.token_bytes(32)).decode())
    os.chmod(work / 'key', 0o600)
    password = secrets.token_urlsafe(24)
    token = secrets.token_urlsafe(24)
    env = dict({k: v for k, v in os.environ.items() if not k.startswith('NOCONE_')}, NOCONE_DATABASE_URL=database, NOCONE_VM_URL=f'http://127.0.0.1:{VMPORT}',
               NOCONE_SECRET_KEY_FILE=str(work / 'key'), NOCONE_COOKIE_SECURE='false', NOCONE_LISTEN=f'127.0.0.1:{LISTEN}', NOCONE_METRICS_TOKEN=token, NOCONE_METRIC_SPOOL=str(work / 'spool'))
    if os.fork():
        print(f'Soak started for {days} days in {work}. Read the result with: soak.py report {work}')
        return
    os.setsid()
    devnull = os.open(os.devnull, os.O_RDWR)
    for fd in (0, 1, 2):
        os.dup2(devnull, fd)
    log = lambda name: open(work / f'{name}.log', 'ab')
    vm_proc = subprocess.Popen([vm, f'-httpListenAddr=127.0.0.1:{VMPORT}', f'-storageDataPath={work}/vm', '-retentionPeriod=30d'], stdout=log('vm'), stderr=subprocess.STDOUT)
    sim_proc = subprocess.Popen([sim, '-devices', str(DEVICES), '-port', str(SIMPORT), '-ports', '8', '-plain'], stdout=log('sim'), stderr=subprocess.STDOUT)
    time.sleep(3)
    subprocess.run([binary, 'migrate'], env=env, check=True, stdout=log('server'), stderr=subprocess.STDOUT)
    subprocess.run([binary, 'user', 'create', '--username', 'soak-admin', '--tenant', 'Soak', '--password-stdin'], env=env, input=password.encode(), check=True, stdout=log('server'), stderr=subprocess.STDOUT)
    restarts = 0
    server = subprocess.Popen([binary, 'server'], env=env, stdout=log('server'), stderr=subprocess.STDOUT)
    base = f'http://127.0.0.1:{LISTEN}'
    opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))

    def call(method, path, body=None):
        req = urllib.request.Request(base + '/api/v1' + path, method=method, data=json.dumps(body).encode() if body is not None else None, headers={'Content-Type': 'application/json'})
        with opener.open(req, timeout=60) as r:
            data = r.read()
            return json.loads(data) if data else None

    for _ in range(60):
        try:
            call('POST', '/auth/login', {'username': 'soak-admin', 'password': password})
            break
        except Exception:
            time.sleep(1)
    for i in range(DEVICES):
        call('POST', '/devices', {'host': '127.0.0.1', 'port': SIMPORT + i, 'display_name': f'soak{i}', 'poll_interval_s': 60, 'force': True, 'snmp': {'version': '2c', 'community': 'public'}})
    begun = time.time()
    (work / 'info.json').write_text(json.dumps({'days': days, 'started': datetime.datetime.now(datetime.timezone.utc).isoformat(), 'devices': DEVICES, 'poll_interval_s': 60}))
    out = open(work / 'soak.csv', 'a', newline='')
    writer = csv.DictWriter(out, FIELDS)
    writer.writeheader()
    stop = {'now': False}
    signal.signal(signal.SIGTERM, lambda *_: stop.update(now=True))
    while not stop['now'] and time.time() - begun < days * 86400:
        # A soak must not be what fills this machine's disk.
        if shutil.disk_usage(work).free < MIN_FREE_BYTES:
            (work / 'out-of-disk').write_text(datetime.datetime.now(datetime.timezone.utc).isoformat())
            break
        row = dict.fromkeys(FIELDS, '')
        row['time'] = datetime.datetime.now(datetime.timezone.utc).isoformat(timespec='seconds')
        row['hours'] = round((time.time() - begun) / 3600, 2)
        # A crash is what a soak is looking for, so it's counted, then the run goes on to see what else shows up.
        if not alive(server):
            restarts += 1
            server = subprocess.Popen([binary, 'server'], env=env, stdout=log('server'), stderr=subprocess.STDOUT)
            time.sleep(10)
        row['server_restarts'] = restarts
        try:
            row['server_rss_mb'] = rss(server.pid)
            row['server_fds'] = len(os.listdir(f'/proc/{server.pid}/fd'))
            status = open(f'/proc/{server.pid}/stat').read().rsplit(')', 1)[1].split()
            row['server_threads'] = status[17]
            row['server_cpu_seconds'] = (int(status[11]) + int(status[12])) // os.sysconf('SC_CLK_TCK')
            row['sim_rss_mb'] = rss(sim_proc.pid) if alive(sim_proc) else ''
            row['vm_rss_mb'] = rss(vm_proc.pid) if alive(vm_proc) else ''
            row['vm_disk_mb'] = disk_mb(work / 'vm')
            before = time.time()
            devices = call('GET', '/devices?limit=1000')
            row['api_ms'] = int((time.time() - before) * 1000)
            row['devices'] = len(devices)
            row['up'] = sum(1 for d in devices if d['status'] == 'up')
            req = urllib.request.Request(base + '/metrics', headers={'Authorization': 'Bearer ' + token})
            with urllib.request.urlopen(req, timeout=30) as r:
                for line in r.read().decode().splitlines():
                    if line.startswith('nocone_polls_late'):
                        row['late_polls'] = line.split()[-1]
            row['errors_in_log'] = sum(1 for line in open(work / 'server.log', errors='replace') if '"level":"ERROR"' in line)
        except Exception as error:
            row['api_ms'] = f'failed: {type(error).__name__}'
            try:
                call('POST', '/auth/login', {'username': 'soak-admin', 'password': password})
            except Exception:
                pass
        writer.writerow(row)
        out.flush()
        end = time.time() + 60
        while time.time() < end and not stop['now']:
            time.sleep(1)
    if not (work / 'out-of-disk').exists():
        (work / 'finished').write_text(str(time.time() - begun))
    for p in (server, sim_proc, vm_proc):
        p.terminate()
    os._exit(0)


def trend(rows, field):
    """Growth per day from the first third to the last third, ignoring the warm-up."""
    points = [(float(r['hours']), float(r[field])) for r in rows if r[field] not in ('', None)]
    points = [p for p in points if p[0] >= 1]
    if len(points) < 30:
        return None, None, None
    third = len(points) // 3
    first, last = points[:third], points[-third:]
    a, b = sum(p[1] for p in first) / third, sum(p[1] for p in last) / third
    span = (sum(p[0] for p in last) - sum(p[0] for p in first)) / third / 24
    return a, b, (b - a) / span if span > 0 else 0


def report(work):
    work = pathlib.Path(work)
    info = json.loads((work / 'info.json').read_text())
    rows = list(csv.DictReader(open(work / 'soak.csv')))
    if not rows:
        sys.exit('No measurements yet.')
    hours = float(rows[-1]['hours'])
    done = (work / 'finished').exists()
    print(f"Ran {hours:.1f} of {info['days'] * 24} hours, {info['devices']} devices every {info['poll_interval_s']} s. {'Finished.' if done else 'Still running.' if (time.time() - os.path.getmtime(work / 'soak.csv')) < 300 else 'STOPPED EARLY: no measurement for over 5 minutes, perhaps a reboot.'}")
    if (work / 'out-of-disk').exists():
        print('STOPPED EARLY: the disk nearly ran out, so the run ended itself.')
    failed = [r for r in rows if str(r['api_ms']).startswith('failed')]
    last = rows[-1]
    print(f"Measurements {len(rows)}, failed {len(failed)}. Server restarts {last['server_restarts']}. Errors in log {last['errors_in_log']}. Late polls {last['late_polls']}.")
    print(f"Devices up at the last measurement: {last['up']} of {last['devices']}.")
    problems = []
    for field, label, limit in [('server_rss_mb', 'Server memory, MB', 20), ('server_fds', 'Open files', 5), ('server_threads', 'Threads', 2), ('vm_disk_mb', 'Metric store disk, MB', None)]:
        a, b, per_day = trend(rows, field)
        if a is None:
            print(f'{label}: not enough data yet')
            continue
        print(f'{label}: {a:.0f} then {b:.0f}, {per_day:+.1f} a day')
        if limit is not None and per_day > limit:
            problems.append(f'{label} grows by {per_day:.1f} a day')
    latencies = sorted(int(r['api_ms']) for r in rows if str(r['api_ms']).isdigit())
    if latencies:
        print(f'Device list: median {latencies[len(latencies) // 2]} ms, slowest {latencies[-1]} ms.')
    if int(last['server_restarts'] or 0) > 0:
        problems.append('the server crashed')
    if failed:
        problems.append(f'{len(failed)} measurements failed')
    if last['up'] != last['devices']:
        problems.append('not every device is up')
    if not done or hours < info['days'] * 24 * 0.99:
        print('Verdict: NOT FINISHED, so this proves nothing yet.' + (f" Already seen: {'; '.join(problems)}." if problems else ''))
    elif problems:
        print('Verdict: FAILED: ' + '; '.join(problems))
    else:
        print('Verdict: PASSED.')


if __name__ == '__main__':
    if len(sys.argv) >= 3 and sys.argv[1] == 'report':
        report(sys.argv[2])
    elif len(sys.argv) == 7 and sys.argv[1] == 'start' and os.environ.get('SOAK_DATABASE_URL'):
        start(sys.argv[2], sys.argv[3], sys.argv[4], sys.argv[5], os.environ['SOAK_DATABASE_URL'], float(sys.argv[6]))
    else:
        sys.exit(__doc__)
