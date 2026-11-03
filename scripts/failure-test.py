#!/usr/bin/env python3
"""Kills things and checks that NOCOne recovers. Uses its own PostgreSQL, VictoriaMetrics, simulators and ports.

Usage: failure-test.py WORKDIR NEW_BINARY OLD_BINARY SIM_BINARY PG_BIN VM_BINARY
Run with LD_LIBRARY_PATH set if PostgreSQL needs it. Results are printed, and a failed check exits non-zero.
"""
import base64, datetime, http.cookiejar, json, os, pathlib, secrets, shutil, signal, subprocess, sys, time, urllib.error, urllib.request

W, NEW, OLD, SIM, PG, VM = pathlib.Path(sys.argv[1]), sys.argv[2], sys.argv[3], sys.argv[4], pathlib.Path(sys.argv[5]), sys.argv[6]
PGPORT, VMPORT, SIMPORT, DEVICES, INTERVAL = 55433, 18428, 17000, 30, 5
PASSWORD = secrets.token_urlsafe(18)
failures = []


def check(ok, what):
    print(('PASS  ' if ok else 'FAIL  ') + what, flush=True)
    if not ok:
        failures.append(what)


shutil.rmtree(W, ignore_errors=True)
W.mkdir(parents=True)
(W / 'key').write_text(base64.b64encode(secrets.token_bytes(32)).decode())
os.chmod(W / 'key', 0o600)
DB = f'postgres://nocone_ft:{PASSWORD}@127.0.0.1:{PGPORT}/ft?sslmode=disable'
ENV = dict(os.environ, NOCONE_DATABASE_URL=DB, NOCONE_VM_URL=f'http://127.0.0.1:{VMPORT}', NOCONE_SECRET_KEY_FILE=str(W / 'key'), NOCONE_COOKIE_SECURE='false')
for k in ('NOCONE_SYSLOG_UDP', 'NOCONE_SYSLOG_TCP', 'NOCONE_TRAP_LISTEN', 'NOCONE_FLOW_LISTEN'):
    ENV.pop(k, None)
procs = {}


def log(name):
    return open(W / f'{name}.log', 'a')


def pgctl(*args):
    subprocess.run([PG / 'pg_ctl', '-D', W / 'pg', '-w', '-l', W / 'pg.log', *args], check=True, stdout=subprocess.DEVNULL)


def psql(sql):
    subprocess.run([PG / 'psql', '-h', '127.0.0.1', '-p', str(PGPORT), '-U', 'postgres', '-d', 'postgres', '-qc', sql], check=True, stdout=subprocess.DEVNULL)


def start_vm():
    procs['vm'] = subprocess.Popen([VM, f'-httpListenAddr=127.0.0.1:{VMPORT}', f'-storageDataPath={W}/vm', '-retentionPeriod=1d'], stdout=log('vm'), stderr=subprocess.STDOUT)


def start(name, binary, port, spool=False):
    env = dict(ENV, NOCONE_LISTEN=f'127.0.0.1:{port}')
    if spool:
        env['NOCONE_METRIC_SPOOL'] = str(W / f'spool-{name}')
    procs[name] = subprocess.Popen([binary, 'server'], env=env, stdout=log(name), stderr=subprocess.STDOUT)
    wait(lambda: get(f'http://127.0.0.1:{port}/readyz') in (200, 204), f'{name} ready', 30)


def get(url):
    try:
        with urllib.request.urlopen(url, timeout=3) as r:
            return r.status
    except urllib.error.HTTPError as e:
        return e.code
    except Exception:
        return 0


def wait(cond, what, limit):
    end = time.time() + limit
    while time.time() < end:
        try:
            if cond():
                return True
        except Exception:
            pass
        time.sleep(0.3)
    print('      timed out waiting for', what, flush=True)
    return False


class Api:
    def __init__(self, port):
        self.base = f'http://127.0.0.1:{port}/api/v1'
        self.op = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))
        self.call('POST', '/auth/login', {'username': 'ft-admin', 'password': PASSWORD})

    def call(self, method, path, body=None):
        req = urllib.request.Request(self.base + path, method=method, data=json.dumps(body).encode() if body is not None else None, headers={'Content-Type': 'application/json'})
        with self.op.open(req, timeout=15) as r:
            data = r.read()
            return json.loads(data) if data else None


def staleness(api):
    """Seconds since each device was polled."""
    now = time.time()
    out = []
    for d in api.call('GET', '/devices?limit=500'):
        if d['last_polled_at'] is None:
            out.append(1e9)
        else:
            out.append(now - datetime.datetime.fromisoformat(d['last_polled_at'].replace('Z', '+00:00')).timestamp())
    return out


def watch(api, seconds, label):
    """Largest gap any device went without a poll over this time, and how many answers failed."""
    worst, errors = 0, 0
    end = time.time() + seconds
    while time.time() < end:
        try:
            worst = max(worst, max(staleness(api)))
        except Exception:
            errors += 1
        time.sleep(1)
    print(f'      {label}: longest any device went unpolled {worst:.1f}s, failed status reads {errors}', flush=True)
    return worst, errors


def down(name, sig=signal.SIGKILL):
    procs[name].send_signal(sig)
    procs[name].wait()


try:
    subprocess.run([PG / 'initdb', '-D', W / 'pg', '-U', 'postgres', '-A', 'trust', '--encoding=UTF8', '--locale=C.UTF-8', *([f'-L{sys.argv[7]}'] if len(sys.argv) > 7 else [])], check=True, stdout=subprocess.DEVNULL)
    with open(W / 'pg' / 'postgresql.conf', 'a') as f:
        f.write(f"port={PGPORT}\nlisten_addresses='127.0.0.1'\nunix_socket_directories='{W}'\n")
    pgctl('start')
    psql(f"CREATE ROLE nocone_ft LOGIN PASSWORD '{PASSWORD}'")
    psql('CREATE DATABASE ft OWNER nocone_ft')
    start_vm()
    wait(lambda: get(f'http://127.0.0.1:{VMPORT}/health') == 200, 'metric store', 15)
    procs['sim'] = subprocess.Popen([SIM, '-devices', str(DEVICES), '-port', str(SIMPORT), '-ports', '4', '-plain'], stdout=log('sim'), stderr=subprocess.STDOUT)
    subprocess.run([OLD, 'migrate'], env=ENV, check=True, stdout=log('migrate'), stderr=subprocess.STDOUT)
    subprocess.run([OLD, 'user', 'create', '--username', 'ft-admin', '--tenant', 'FT', '--password-stdin'], env=ENV, input=PASSWORD.encode(), check=True, stdout=subprocess.DEVNULL)

    print('--- Rolling upgrade from the older version', flush=True)
    start('a', OLD, 18091)
    start('b', OLD, 18092)
    api_a, api_b = Api(18091), Api(18092)
    for i in range(DEVICES):
        api_a.call('POST', '/devices', {'host': '127.0.0.1', 'port': SIMPORT + i, 'display_name': f'd{i}', 'poll_interval_s': INTERVAL, 'snmp': {'version': '2c', 'community': 'public'}})
    check(wait(lambda: max(staleness(api_a)) < 30, 'first polls', 60), 'two old instances poll every device')
    worst, _ = watch(api_b, 12, 'both old')
    # New schema first, with the old version still running on it.
    subprocess.run([NEW, 'migrate'], env=ENV, check=True, stdout=log('migrate'), stderr=subprocess.STDOUT)
    worst, errors = watch(api_b, 15, 'old version on the new schema')
    check(worst < INTERVAL * 3 and errors == 0, 'the old version keeps working on the new schema')
    down('a', signal.SIGTERM)
    start('a', NEW, 18091, spool=True)
    api_a = Api(18091)
    worst, errors = watch(api_b, 15, 'one old, one new')
    check(worst < INTERVAL * 3 and errors == 0, 'old and new run side by side')
    down('b', signal.SIGTERM)
    start('b', NEW, 18092, spool=True)
    api_b = Api(18092)
    worst, errors = watch(api_a, 15, 'both new')
    check(worst < INTERVAL * 3 and errors == 0, 'rolling upgrade finished without a polling gap')

    print('--- Instance killed', flush=True)
    down('a')
    worst, errors = watch(api_b, 25, 'after kill -9 of one instance')
    check(worst < INTERVAL * 4 and errors == 0, 'the other instance took over every device')
    start('a', NEW, 18091, spool=True)
    api_a = Api(18091)

    print('--- Database lost', flush=True)
    pgctl('stop', '-m', 'immediate')
    time.sleep(15)
    check(procs['a'].poll() is None and procs['b'].poll() is None, 'servers stay up while the database is down')
    check(get('http://127.0.0.1:18091/healthz') in (200, 204), 'liveness still answers')
    check(get('http://127.0.0.1:18091/readyz') not in (200, 204), 'readiness reports the database is down')
    pgctl('start')
    recovered = wait(lambda: max(staleness(api_a)) < INTERVAL * 2, 'polling to recover', 60)
    check(recovered, 'polling recovers on its own when the database returns')
    print('      session survived:', bool(api_a.call('GET', '/auth/me')), flush=True)

    print('--- Metric store lost', flush=True)
    before = time.time()
    down('vm')
    time.sleep(25)
    spooled = sum(len(list((W / f'spool-{n}').glob('*.prom'))) for n in 'ab')
    check(spooled > 0, f'samples held on disk during the outage ({spooled} batches)')
    worst, errors = watch(api_a, 6, 'polling with the metric store down')
    check(worst < INTERVAL * 4 and errors == 0, 'polling carries on without the metric store')
    gap_end = time.time()
    start_vm()
    wait(lambda: get(f'http://127.0.0.1:{VMPORT}/health') == 200, 'metric store', 15)
    drained = wait(lambda: sum(len(list((W / f'spool-{n}').glob('*.prom'))) for n in 'ab') == 0, 'the spool to drain', 60)
    check(drained, 'the spool drains when the metric store returns')
    time.sleep(35)  # samples become searchable shortly after they're stored
    url = f'http://127.0.0.1:{VMPORT}/api/v1/query_range?query=count(nocone_device_up)&start={int(before)}&end={int(gap_end)}&step=5s'
    with urllib.request.urlopen(url, timeout=10) as r:
        result = json.load(r)['data']['result']
    points = result[0]['values'] if result else []
    print(f'      points during the outage: {len(points)} of about {int((gap_end - before) / 5)}', flush=True)
    check(len(points) >= int((gap_end - before) / 5) * 0.7, 'graphs have no gap for the outage')

    print('--- Each server stopped cleanly', flush=True)
    for name in 'ab':
        procs[name].send_signal(signal.SIGTERM)
        try:
            procs[name].wait(timeout=30)
            check(procs[name].returncode == 0, f'{name} exits cleanly on SIGTERM')
        except subprocess.TimeoutExpired:
            check(False, f'{name} exits on SIGTERM within 30s')
finally:
    for name, p in procs.items():
        if p.poll() is None:
            p.kill()
    subprocess.run([PG / 'pg_ctl', '-D', W / 'pg', '-m', 'immediate', 'stop'], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)

print('\nFAILED:' if failures else '\nAll checks passed.', failures if failures else '', flush=True)
sys.exit(1 if failures else 0)
