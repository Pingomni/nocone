#!/usr/bin/env python3
"""Fails over to a real PostgreSQL replica, brings the old primary back, then rebuilds from a backup.
Uses its own clusters, metric store, simulators and ports.

Usage: failover-test.py WORKDIR NOCONE_BINARY SIM_BINARY PG_BIN VM_BINARY REPO
Results are printed, and a failed check exits non-zero.
"""
import base64, datetime, http.cookiejar, json, os, pathlib, secrets, shutil, signal, subprocess, sys, time, urllib.error, urllib.request

W, BIN, SIM, PG, VM, REPO = pathlib.Path(sys.argv[1]), sys.argv[2], sys.argv[3], pathlib.Path(sys.argv[4]), sys.argv[5], pathlib.Path(sys.argv[6])
P1, P2, P3, VMPORT, SIMPORT, APP, DEVICES, INTERVAL = 55441, 55442, 55443, 18438, 17100, 18095, 20, 5
PASSWORD = secrets.token_urlsafe(18)
failures = []
procs = {}


def check(ok, what):
    print(('PASS  ' if ok else 'FAIL  ') + what, flush=True)
    if not ok:
        failures.append(what)


def run(*args, **kw):
    return subprocess.run([str(a) for a in args], check=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, **kw)


def ctl(name, *args):
    run(PG / 'pg_ctl', '-D', W / name, '-w', '-l', W / f'{name}.log', *args)


def sql(port, query, db='postgres', user='postgres'):
    return run(PG / 'psql', '-h', '127.0.0.1', '-p', port, '-U', user, '-d', db, '-Atqc', query).stdout.decode().strip()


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
    def __init__(self, port=APP):
        self.base = f'http://127.0.0.1:{port}/api/v1'
        self.op = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))
        self.call('POST', '/auth/login', {'username': 'fo-admin', 'password': PASSWORD})

    def call(self, method, path, body=None):
        req = urllib.request.Request(self.base + path, method=method, data=json.dumps(body).encode() if body is not None else None, headers={'Content-Type': 'application/json'})
        with self.op.open(req, timeout=15) as r:
            data = r.read()
            return json.loads(data) if data else None


def stale(api):
    now = time.time()
    return max(1e9 if d['last_polled_at'] is None else now - datetime.datetime.fromisoformat(d['last_polled_at'].replace('Z', '+00:00')).timestamp() for d in api.call('GET', '/devices?limit=500'))


def polled_since(api, moment):
    """True once every device has answered a poll that started after this moment."""
    devices = api.call('GET', '/devices?limit=500')
    return all(d['status'] == 'up' and d['last_polled_at'] and datetime.datetime.fromisoformat(d['last_polled_at'].replace('Z', '+00:00')).timestamp() > moment for d in devices)


def start_app(env):
    procs['app'] = subprocess.Popen([BIN, 'server'], env=env, stdout=open(W / 'app.log', 'a'), stderr=subprocess.STDOUT)
    return wait(lambda: get(f'http://127.0.0.1:{APP}/readyz') in (200, 204), 'server ready', 40)


def stop_app():
    procs['app'].send_signal(signal.SIGTERM)
    procs['app'].wait()


def add_device(api, i, label):
    api.call('POST', '/devices', {'host': '127.0.0.1', 'port': SIMPORT + i, 'display_name': label, 'poll_interval_s': INTERVAL, 'force': True, 'snmp': {'version': '2c', 'community': 'public'}})


def rows(port):
    return int(sql(port, 'SELECT count(*) FROM devices', 'fo'))


shutil.rmtree(W, ignore_errors=True)
W.mkdir(parents=True)
(W / 'key').write_text(base64.b64encode(secrets.token_bytes(32)).decode())
os.chmod(W / 'key', 0o600)
BASE = {k: v for k, v in os.environ.items() if not k.startswith('NOCONE_')}
BASE.update(NOCONE_VM_URL=f'http://127.0.0.1:{VMPORT}', NOCONE_SECRET_KEY_FILE=str(W / 'key'), NOCONE_LISTEN=f'127.0.0.1:{APP}', NOCONE_COOKIE_SECURE='false')
# Both servers are listed, and the driver looks for whichever accepts writes.
ENV = dict(BASE, NOCONE_DATABASE_URL=f'postgres://nocone_fo:{PASSWORD}@127.0.0.1:{P1},127.0.0.1:{P2}/fo?sslmode=disable&target_session_attrs=read-write')

try:
    print('--- Replication', flush=True)
    # Checksums let pg_rewind turn the old primary back into a replica.
    run(PG / 'initdb', '-D', W / 'a', '-U', 'postgres', '-A', 'trust', '-k', '--encoding=UTF8', '--locale=C.UTF-8')
    with open(W / 'a' / 'postgresql.conf', 'a') as f:
        f.write(f"port={P1}\nlisten_addresses='127.0.0.1'\nunix_socket_directories='{W}'\nwal_level=replica\nmax_wal_senders=5\nhot_standby=on\nwal_keep_size=256MB\n")
    ctl('a', 'start')
    sql(P1, f"CREATE ROLE nocone_fo LOGIN PASSWORD '{PASSWORD}'")
    sql(P1, 'CREATE DATABASE fo OWNER nocone_fo')
    run(PG / 'pg_basebackup', '-h', '127.0.0.1', '-p', P1, '-U', 'postgres', '-D', W / 'b', '-R', '-X', 'stream')
    os.chmod(W / 'b', 0o700)
    with open(W / 'b' / 'postgresql.conf', 'a') as f:
        f.write(f'port={P2}\n')
    ctl('b', 'start')
    check(wait(lambda: sql(P1, 'SELECT count(*) FROM pg_stat_replication') == '1', 'replica', 20), 'the replica follows the primary')

    procs['vm'] = subprocess.Popen([VM, f'-httpListenAddr=127.0.0.1:{VMPORT}', f'-storageDataPath={W}/vm'], stdout=open(W / 'vm.log', 'a'), stderr=subprocess.STDOUT)
    wait(lambda: get(f'http://127.0.0.1:{VMPORT}/health') == 200, 'metric store', 15)
    procs['sim'] = subprocess.Popen([SIM, '-devices', str(DEVICES + 2), '-port', str(SIMPORT), '-ports', '4', '-plain'], stdout=open(W / 'sim.log', 'a'), stderr=subprocess.STDOUT)
    run(BIN, 'migrate', env=ENV)
    run(BIN, 'user', 'create', '--username', 'fo-admin', '--tenant', 'FO', '--password-stdin', env=ENV, input=PASSWORD.encode())
    check(start_app(ENV), 'the server starts with both database addresses')
    api = Api()
    for i in range(DEVICES):
        add_device(api, i, f'd{i}')
    check(wait(lambda: stale(api) < 3 * INTERVAL, 'first polls', 60), 'every device is polled')
    time.sleep(2 * INTERVAL)
    check(wait(lambda: rows(P2) == DEVICES, 'rows on the replica', 15), 'the data reached the replica')
    check(int(run(PG / 'psql', '-h', '127.0.0.1', '-p', P2, '-U', 'postgres', '-d', 'fo', '-Atqc', 'SELECT pg_is_in_recovery()::int').stdout) == 1, 'the replica is read-only')

    print('--- Primary lost, replica promoted', flush=True)
    lsn = sql(P1, 'SELECT pg_current_wal_lsn()')
    ctl('a', 'stop', '-m', 'immediate')
    lost = time.time()
    time.sleep(5)
    check(rows(P2) == DEVICES, 'all devices are on the replica')
    ctl('b', 'promote')
    promoted = time.time()
    recovered = wait(lambda: polled_since(api, promoted), 'polling on the new primary', 120)
    print(f'      primary lost to polling again: {time.time() - lost:.1f}s, of which after promotion {time.time() - promoted:.1f}s', flush=True)
    check(recovered, 'polling recovers on the new primary without restarting the server')
    check(len(api.call('GET', '/devices?limit=500')) == DEVICES, 'the existing session still works')
    add_device(api, DEVICES, 'after-failover')
    check(rows(P2) == DEVICES + 1, 'writes land on the new primary')
    print(f'      old primary stopped at {lsn}', flush=True)

    print('--- Old primary brought back as a replica', flush=True)
    # A clean stop is needed before a rewind, because it was stopped abruptly.
    run(PG / 'postgres', '--single', '-D', W / 'a', '-c', 'config_file=' + str(W / 'a' / 'postgresql.conf'), 'postgres', input=b'')
    run(PG / 'pg_rewind', '--target-pgdata', W / 'a', '--source-server', f'host=127.0.0.1 port={P2} user=postgres dbname=postgres')
    (W / 'a' / 'standby.signal').write_text('')
    # A rewind copies the source's settings too, including its port.
    with open(W / 'a' / 'postgresql.auto.conf', 'a') as f:
        f.write(f"port={P1}\nprimary_conninfo='host=127.0.0.1 port={P2} user=postgres'\n")
    ctl('a', 'start')
    check(wait(lambda: sql(P2, 'SELECT count(*) FROM pg_stat_replication') == '1', 'rejoin', 30), 'the old primary follows the new one')
    add_device(api, DEVICES + 1, 'after-rejoin')
    check(wait(lambda: rows(P1) == DEVICES + 2, 'rows on the old primary', 15), 'new data reaches it')
    moment = time.time()
    check(wait(lambda: polled_since(api, moment), 'polls after the rejoin', 30), 'polling carries on, and the read-only server is never used for writes')

    print('--- Disaster: everything lost, rebuilt from a backup', flush=True)
    sql(P2, 'CREATE ROLE nocone_backup LOGIN BYPASSRLS')
    sql(P2, 'GRANT pg_read_all_data TO nocone_backup')
    env = dict(ENV, NOCONE_BACKUP_DATABASE_URL=f'postgres://nocone_backup@127.0.0.1:{P2}/fo?sslmode=disable', PG_DUMP=str(PG / 'pg_dump'), PG_RESTORE=str(PG / 'pg_restore'))
    run('bash', REPO / 'scripts' / 'backup.sh', W / 'backups', env=env)
    backup = next((W / 'backups').iterdir())
    check((backup / 'database.dump').exists() and (backup / 'secret.key').exists(), 'the backup holds the database and the key')
    wanted = rows(P2)
    stop_app()
    ctl('a', 'stop', '-m', 'immediate')
    ctl('b', 'stop', '-m', 'immediate')
    shutil.rmtree(W / 'a')
    shutil.rmtree(W / 'b')
    (W / 'key').unlink()

    started = time.time()
    run(PG / 'initdb', '-D', W / 'c', '-U', 'postgres', '-A', 'trust', '--encoding=UTF8', '--locale=C.UTF-8')
    with open(W / 'c' / 'postgresql.conf', 'a') as f:
        f.write(f"port={P3}\nlisten_addresses='127.0.0.1'\nunix_socket_directories='{W}'\n")
    ctl('c', 'start')
    sql(P3, f"CREATE ROLE nocone_fo LOGIN PASSWORD '{PASSWORD}'")
    sql(P3, 'CREATE DATABASE fo OWNER nocone_fo')
    # The dump's owner role must exist already, and the backup role isn't part of it.
    restore = dict(os.environ, PG_RESTORE=str(PG / 'pg_restore'))
    run('bash', REPO / 'scripts' / 'restore.sh', backup, f'postgres://postgres@127.0.0.1:{P3}/fo?sslmode=disable', env=restore)
    shutil.copy(backup / 'secret.key', W / 'key')
    new = dict(BASE, NOCONE_DATABASE_URL=f'postgres://nocone_fo:{PASSWORD}@127.0.0.1:{P3}/fo?sslmode=disable')
    run(BIN, 'migrate', env=new)
    check(start_app(new), 'the server starts on the rebuilt database')
    api = Api()
    check(rows(P3) == wanted, f'all {wanted} devices came back, and the old password still signs in')
    before = time.time()
    time.sleep(1)
    # A fresh poll only succeeds if the restored key can still decrypt the SNMP credentials.
    polled = wait(lambda: polled_since(api, before), 'polls after the rebuild', 60)
    check(polled, 'every device is polled again, so the restored key decrypts its credentials')
    print(f'      rebuild, from empty to polling: {time.time() - started:.1f}s', flush=True)
finally:
    for p in procs.values():
        if p.poll() is None:
            p.kill()
    for name in 'abc':
        if (W / name / 'postmaster.pid').exists():
            subprocess.run([str(PG / 'pg_ctl'), '-D', str(W / name), '-m', 'immediate', 'stop'], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)

print('\nAll checks passed.' if not failures else f'\n{len(failures)} failed: {failures}', flush=True)
sys.exit(1 if failures else 0)
