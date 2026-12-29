"""Throwaway databases for the proxy tests: MariaDB from the installed server, PostgreSQL and ClickHouse in rootless podman.

Everything listens on loopback or a private socket and is removed on exit. The passwords are made-up test values.
"""
import atexit
import json
import os
import shutil
import signal
import socket
import subprocess
import sys
import tempfile
import time
from pathlib import Path

POSTGRES = 'docker.io/library/postgres@sha256:ef257d85f76e48da1c64832459b59fcaba1a4dac97bf5d7450c77753542eee94'
CLICKHOUSE = 'docker.io/clickhouse/clickhouse-server@sha256:87e0a5b72f5465b18eacca7c76850e7ff551c9795c50e451f5646299e5e24146'
SENTINEL = 'sentinel-pw-7f3a91'   # the one password every fixture account uses
STOP = []
PRIVATE = []   # this run's private temp dir: log copies, container logs and the ClickHouse config; removed with the run
START_SECONDS = 45   # per attempt; two attempts make the 90 s a start used to be given


@atexit.register
def _cleanup():
    for fn in reversed(STOP):
        try:
            fn()
        except Exception:
            pass
    STOP.clear()
    for path in PRIVATE:
        shutil.rmtree(path, ignore_errors=True)
    PRIVATE.clear()


def _terminate(number, frame):
    # Clean up and leave now. sys.exit would raise SystemExit, which unittest catches as one test's error and then
    # runs every remaining test, starting more containers; os._exit cannot be caught.
    _cleanup()
    os._exit(128 + number)


try:
    for _number in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
        signal.signal(_number, _terminate)
except ValueError:   # imported off the main thread: no handlers, the watcher still covers the run
    pass


def started(pid):
    """A process's start time in clock ticks, or None once it is gone: with the pid, an identity no reuse repeats.

    A zombie is gone too: it has ended and only waits for its parent to read its status.
    """
    try:
        with open(f'/proc/{pid}/stat') as f:
            fields = f.read().rsplit(')', 1)[1].split()
    except OSError:
        return None
    return None if len(fields) < 20 or fields[0] == 'Z' else fields[19]


RUN = f'{os.getpid()}-{started(os.getpid())}'   # this run's identity: a reused pid is another run


def dead(run):
    """True when the run `pid-start` is over: its pid is gone or now belongs to a later process."""
    pid, _, start = run.partition('-')
    return not pid.isdigit() or started(pid) != start


SCRATCH = Path(__file__).resolve().parents[3] / 'tmp'   # never /tmp
DATA_ROOM = 512 << 20   # free space a MariaDB datadir wants: its redo log alone is about 100 MB


def runtime_base(env=None):
    """This run's tmpfs home for database files, $XDG_RUNTIME_DIR/agent-bus-db, or None without one."""
    run = (os.environ if env is None else env).get('XDG_RUNTIME_DIR', '')
    return Path(run) / 'agent-bus-db' if run and os.path.isdir(run) else None


def fstype(path):
    return subprocess.run(['stat', '-f', '-c', '%T', str(path)], capture_output=True, text=True).stdout.strip()


def free(path):
    st = os.statvfs(path)
    return st.f_bavail * st.f_frsize


def data_base(env=None):
    """(where a datadir goes, why): tmpfs when there is room, so a test never waits on a disk's fsync; else tmp/."""
    base = runtime_base(env)
    if base is None:
        return SCRATCH, 'tmp/: no XDG_RUNTIME_DIR'
    kind = fstype(base.parent)
    if kind != 'tmpfs':
        return SCRATCH, f'tmp/: {base.parent} is {kind or "of an unknown type"}, not tmpfs'
    room = free(base.parent)
    if room < DATA_ROOM:
        return SCRATCH, f'tmp/: {base.parent} has {room >> 20} MB free, under {DATA_ROOM >> 20} MB'
    return base, 'tmpfs'


def sweep():
    """Remove the private dirs of runs that are over: a SIGKILL leaves them, and so does a watcher killed with it."""
    bases = [SCRATCH] + [b for b in [runtime_base()] if b is not None]
    for path in (p for base in bases for p in base.glob('ab-db-*-*-*-*')):
        parts = path.name.split('-')   # ab-db-<kind>-<pid>-<start>-<random>
        if len(parts) >= 6 and parts[2] in ('fixture', 'maria') and dead(f'{parts[3]}-{parts[4]}'):
            shutil.rmtree(path, ignore_errors=True)


def scratch(kind, base=SCRATCH):
    """A fresh private dir of this run under the repository's tmp/ (or BASE), removed with the run however it ends."""
    Path(base).mkdir(parents=True, exist_ok=True)
    sweep()
    path = tempfile.mkdtemp(prefix=f'ab-db-{kind}-{RUN}-', dir=base)
    watch(f'^podman .* run .*--name ab-db-fixture-{RUN}-', 'rm', '-rf', path)   # a start in flight writes its log here
    return path


def private():
    """The run's own temp dir: the log copies, the containers' logs and the ClickHouse config."""
    if not PRIVATE:
        PRIVATE.append(scratch('fixture'))
    return PRIVATE[0]


# Waits until this run is over (its pid gone or reused), then until no `podman run` of the pattern is still in flight
# (an image pull can take minutes, and a container made after a removal would survive it), then cleans up.
WATCH = r"""alive() { set -- "$2" $(sed 's/.*) //' "/proc/$1/stat" 2>/dev/null); [ "$2" != Z ] && [ "${21}" = "$1" ]; }
pid=${1%%-*}; start=${1#*-}
while alive "$pid" "$start"; do sleep 1; done
if [ -n "$2" ]; then until pgrep -f -- "$2" >/dev/null; [ $? = 1 ]; do sleep 1; done; fi   # an error is not "none"
shift 2
for i in 1 2 3 4 5; do "$@" && break; sleep 2; done   # a store busy with a neighbour's run refuses for a moment
"""


def watch(starting, *cleanup):
    """Run `cleanup` once this run is over, however it went: SIGKILL runs no handler and no atexit.

    `starting` is a regex for the command line of a start still in flight, which the watcher lets finish first. The
    watcher is its own session, so a kill aimed at the test's process group leaves it alone.
    """
    WATCHERS.append(subprocess.Popen(['sh', '-c', WATCH, 'sh', RUN, starting, *cleanup], start_new_session=True,
                                     stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL))


WATCHERS = []   # held, never waited for: each outlives this process by design


def wait(probe, what, seconds=60):
    end = time.time() + seconds
    while time.time() < end:
        try:
            if probe():
                return
        except Exception:
            pass
        time.sleep(0.3)
    raise RuntimeError(f'{what} did not start')


def mariadb():
    """Config for a fresh MariaDB on a unix socket, with accounts app (all), ro, rw and adm."""
    base, why = data_base()
    root = scratch('maria', base)
    data, sock = os.path.join(root, 'data'), os.path.join(root, 'sock')
    print(f'MariaDB datadir: {data} ({why})', file=sys.stderr, flush=True)
    subprocess.run(['mariadb-install-db', '--no-defaults', f'--datadir={data}', '--auth-root-authentication-method=normal',
                    '--skip-test-db'], check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    server = subprocess.Popen(['mariadbd', '--no-defaults', f'--datadir={data}', f'--socket={sock}', '--skip-networking',
                               '--innodb-buffer-pool-size=16M', '--performance-schema=OFF', f'--pid-file={root}/pid'],
                              stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    STOP.append(lambda: (server.terminate(), server.wait(20), shutil.rmtree(root, ignore_errors=True)))
    # The server is stopped only while its pid is still the server: a reused pid is somebody else's process.
    watch('', 'sh', '-c', 'set -- "$@" $(sed "s/.*) //" "/proc/$1/stat" 2>/dev/null); [ "$4" != Z ] && [ "${23}" = "$2" ] && kill "$1";'
          ' sleep 1; rm -rf "$3"', 'sh', str(server.pid), str(started(server.pid)), root)
    import pymysql

    def admin():
        return pymysql.connect(unix_socket=sock, user='root', autocommit=True)
    wait(lambda: admin().close() or True, 'MariaDB')
    c = admin().cursor()
    for sql in ['CREATE DATABASE app',
                'CREATE TABLE app.t (id INT PRIMARY KEY, v VARCHAR(20))',
                "INSERT INTO app.t VALUES (1,'one'),(2,'two')",
                f"CREATE USER 'app'@'localhost' IDENTIFIED BY '{SENTINEL}'", "GRANT ALL ON app.* TO 'app'@'localhost'",
                "GRANT ALL ON *.* TO 'app'@'localhost'",
                f"CREATE USER 'ro'@'localhost' IDENTIFIED BY '{SENTINEL}'", "GRANT SELECT ON app.* TO 'ro'@'localhost'",
                f"CREATE USER 'rw'@'localhost' IDENTIFIED BY '{SENTINEL}'",
                "GRANT SELECT,INSERT,UPDATE,DELETE ON app.* TO 'rw'@'localhost'",
                f"CREATE USER 'adm'@'localhost' IDENTIFIED BY '{SENTINEL}'", "GRANT ALL ON app.* TO 'adm'@'localhost'",
                "CREATE FUNCTION app.sneaky() RETURNS INT MODIFIES SQL DATA BEGIN INSERT INTO app.t VALUES (99,'sneaky'); RETURN 1; END"]:
        c.execute(sql)
    return {'engine': 'mysql', 'socket': sock, 'database': 'app'}


# Nothing of a fixture reaches the host journal: podman's events go nowhere, and each container logs to a capped file in
# the run's private dir (the default for both is journald; J32's leaked container wrote 20,000 lines a minute there).
PODMAN = ('podman', '--events-backend=none')

# Podman's --syslog=false affects Podman, not conmon: it still passes --syslog
# to the monitor. Disable that channel without redirecting its existing stderr.
CONMON_WRAPPER = r"""#!/bin/bash
args=()
for arg; do
  [[ "$arg" == --syslog ]] || args+=("$arg")
done
exec conmon "${args[@]}"
"""


def podman_command():
    """One command for DB and real-Qdrant fixtures, including detached cleanup."""
    helper = Path(private()) / 'conmon-no-syslog'
    if not helper.exists():
        fd, staged = tempfile.mkstemp(prefix='conmon.', dir=helper.parent)
        try:
            with os.fdopen(fd, 'w') as out:
                out.write(CONMON_WRAPPER)
            os.chmod(staged, 0o700)
            os.replace(staged, helper)   # another fixture thread never executes a partial script
        finally:
            Path(staged).unlink(missing_ok=True)
    return (*PODMAN, '--conmon', str(helper))


def podman(*args, check=True):
    return subprocess.run([*podman_command(), *args], check=check, capture_output=True, text=True)


# A container run belongs to a gate or a mutant, which hold this lock; a run outside one is the stray that leaked (J32).
LOCK = ('smoke-gate', 'slow')


def gate_held():
    """Raise unless someone holds the smoke-gate lock: a holders answer that cannot be read is not a held lock."""
    take = f'agent-bus lock {LOCK[0]} {LOCK[1]} --ttl=900s'
    try:
        said = subprocess.run(['agent-bus', 'holders', LOCK[0]], capture_output=True, text=True, timeout=30)
    except (OSError, subprocess.TimeoutExpired) as error:
        raise RuntimeError(f'refused to start a container: cannot ask who holds the {LOCK[1]} lock on {LOCK[0]} ({error})')
    if said.returncode:
        raise RuntimeError(f'refused to start a container: agent-bus holders {LOCK[0]} failed (exit {said.returncode}): '
                           f'{said.stderr.strip()}')
    if not any(line.split()[:2] == list(LOCK) for line in said.stdout.splitlines()):   # "<record> <name> <holder> <left> left"
        raise RuntimeError(f'refused to start a container: nobody holds the {LOCK[1]} lock on {LOCK[0]}; '
                           f'a container run belongs to a gate or a mutant ({take})')


# Measured after the real fixture suite: PostgreSQL 46,888 KiB, ClickHouse
# 3,256 KiB. Explicit bounds leave headroom without an unbounded RAM filesystem.
DATA_TMPFS = {POSTGRES: '/var/lib/postgresql/data:rw,size=128m',
              CLICKHOUSE: '/var/lib/clickhouse:rw,size=32m'}


def container_args(image, name, host_port, port, env, files=()):
    """The ordinary fixture run, shared with the real mount-policy checks."""
    args = ['run', '-d', '--image-volume=ignore', '--name', name, '--label', f'ab-db-fixture={RUN}', '-p', f'127.0.0.1:{host_port}:{port}',
            '--log-driver', 'k8s-file', '--log-opt', f'path={private()}/{name}.ctr.log', '--log-opt', 'max-size=10mb']
    if image in DATA_TMPFS:
        args += ['--tmpfs', DATA_TMPFS[image]]
    for host, inside in files:
        args += ['-v', f'{host}:{inside}:ro,Z']
    for key, value in env.items():
        args += ['-e', f'{key}={value}']
    return [*args, image]


def start_container(name, args):
    """Register both cleanup paths before run, including a start still in flight."""
    STOP.append(lambda: podman('rm', '-f', '-v', '-t', '1', name, check=False))
    watch(f'^podman .* run .*--name {name}( |$)', *podman_command(), 'rm', '-f', '-v', '-t', '1', name)
    podman(*args)


def container(image, port, env, files=()):
    """Start a container with its port on a free loopback port; return (name, host port).

    Refused before any podman call unless someone holds the smoke-gate lock. `files` are (host path, container path)
    pairs mounted read-only. The container's own log is capped, so a chatty server cannot fill the disk; a watcher
    removes the container if this process dies without cleaning up.
    """
    gate_held()
    with socket.socket() as s:
        s.bind(('127.0.0.1', 0))
        host_port = s.getsockname()[1]
    for stale in leaked():   # a killed earlier run's container, cleared before it can hold a port or a disk
        podman('rm', '-f', '-v', '-t', '1', stale, check=False)
    name = f'ab-db-fixture-{RUN}-{host_port}'
    # No --rm: a container that exits must stay listed for diagnose, which copies its logs out before bring_up and STOP remove it.
    # The label scopes this run's containers: diagnostics and cleanup name only these, never a neighbour's.
    # Registered before the run: a run that fails after creating the container still leaves one to remove.
    start_container(name, container_args(image, name, host_port, port, env, files))
    return name, host_port


def speaks_postgres(port):
    """True once something on the port answers PostgreSQL's SSL request with its one byte, S or N.

    The published port accepts connections the moment the container exists, so a connect proves nothing;
    only the server's own answer does, and asking costs the container nothing, unlike podman exec.
    """
    with socket.create_connection(('127.0.0.1', port), timeout=2) as s:
        s.sendall(bytes([0, 0, 0, 8, 4, 210, 22, 47]))
        return s.recv(1) in (b'S', b'N')


def diagnose(what):
    """Say what this run's containers look like and what they last said, so a failed start explains itself."""
    mine = f'label=ab-db-fixture={RUN}'
    print(f'fixture {what} failed; containers of this run:', file=sys.stderr)
    print(podman('ps', '-a', '--filter', mine, '--format', '{{.Names}} {{.Status}}', check=False).stdout, file=sys.stderr)
    for line in podman('ps', '-a', '--filter', mine, '--format', '{{.Names}}', check=False).stdout.split():
        # Copied into the run's private dir first, so the container can be removed and the lines are still there.
        copy = Path(private()) / f'{line}.log'
        said = podman('logs', '--tail', '20', line, check=False)
        copy.write_text(said.stdout + said.stderr)   # a server that writes only to stderr still explains itself
        print(f'--- last lines of {line}', file=sys.stderr)
        print(copy.read_text(), file=sys.stderr)


def bring_up(what, make, ready, setup, seconds=None):
    """Start a container, wait for it, set it up; from scratch once more if it never got there or vanished.

    Two attempts of 45 s are the 90 s one used to be. A container another rootless podman user removed or
    starved is the case this is for (J25): the second attempt starts a fresh one, and a second failure says
    what the containers were doing.
    """
    first = last = None
    seconds = START_SECONDS if seconds is None else seconds
    for _ in (1, 2):
        name, port = make()
        try:
            wait(lambda: ready(name, port), what, seconds)
            setup(name, port)
            return name, port
        except (RuntimeError, subprocess.CalledProcessError) as error:
            first = first or error
            last = error
            diagnose(what)
            podman('rm', '-f', '-v', '-t', '1', name, check=False)
    raise RuntimeError(f'{what} did not start in two attempts: first {first!r}, last {last!r}')


def postgres():
    def ready(name, port):
        return speaks_postgres(port) and podman('exec', name, 'psql', '-U', 'postgres', '-d', 'app', '-c', 'select 1',
                                               check=False).returncode == 0

    def setup(name, port):
        def psql(sql, user='postgres'):
            return podman('exec', name, 'psql', '-U', user, '-d', 'app', '-v', 'ON_ERROR_STOP=1', '-c', sql)
        for sql in ['CREATE TABLE t (id INT PRIMARY KEY, v TEXT)', "INSERT INTO t VALUES (1,'one'),(2,'two')",
                    f"CREATE ROLE ro LOGIN PASSWORD '{SENTINEL}'", f"CREATE ROLE rw LOGIN PASSWORD '{SENTINEL}'",
                    f"CREATE ROLE adm LOGIN PASSWORD '{SENTINEL}'", f"CREATE ROLE app LOGIN PASSWORD '{SENTINEL}'",
                    'GRANT ALL ON t TO app', 'GRANT ALL ON SCHEMA public TO app',
                    'GRANT SELECT ON t TO ro', 'GRANT SELECT,INSERT,UPDATE,DELETE ON t TO rw', 'GRANT ALL ON SCHEMA public TO adm',
                    'GRANT ALL ON t TO adm',
                    'CREATE FUNCTION sneaky() RETURNS int LANGUAGE sql AS $$ INSERT INTO t VALUES (99,\'sneaky\') RETURNING 1 $$',
                    'GRANT EXECUTE ON FUNCTION sneaky() TO ro, rw, adm, app',
                    'CREATE EXTENSION IF NOT EXISTS dblink']:
            psql(sql)
    _, port = bring_up('PostgreSQL', lambda: container(POSTGRES, 5432, {'POSTGRES_PASSWORD': SENTINEL, 'POSTGRES_DB': 'app'}),
                       ready, setup)
    # 'postgres' is a superuser; it is the account the guide warns about.
    return {'engine': 'postgres', 'host': '127.0.0.1', 'port': port, 'database': 'app'}


LOGGING = """<clickhouse><logger><level>warning</level><console>1</console><log remove="remove"/><errorlog remove="remove"/></logger></clickhouse>
"""   # the image logs to /var/log/clickhouse-server without a limit: stdout only, which the container's log cap bounds


def leaked():
    """Names of fixture containers whose test process is gone: what a run that was killed left behind."""
    listing = podman('ps', '-a', '--filter', 'label=ab-db-fixture', '--format', '{{.Names}} {{index .Labels "ab-db-fixture"}}',
                     check=False)
    if listing.returncode:   # a store that cannot be listed is not a store with nothing in it
        raise RuntimeError(f'podman ps failed (exit {listing.returncode}): {listing.stderr.strip()}')
    return [line.split()[0] for line in listing.stdout.splitlines() if dead((line.split() + [''])[1])]


def persistent_leaks():
    """Give a killed run's watcher time to finish without picking up a later neighbour's containers."""
    pending = leaked()
    deadline = time.monotonic() + 30
    while pending:
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            break
        time.sleep(min(1, remaining))
        current = leaked()
        pending = [name for name in pending if name in current]
    return pending


def clickhouse():
    logging = os.path.join(private(), 'logging.xml')
    Path(logging).write_text(LOGGING)

    def sql(name, text):
        return podman('exec', name, 'clickhouse-client', '--user', 'app', '--password', SENTINEL, '-q', text)

    def ready(name, port):
        return sql(name, "SELECT count() FROM system.databases WHERE name = 'app'").stdout.strip() == '1'

    def setup(name, port):
        time.sleep(2)   # the image's own bootstrap server restarts once
        for text in ['CREATE TABLE app.t (id UInt32, v String) ENGINE = MergeTree ORDER BY id',
                     "INSERT INTO app.t VALUES (1,'one'),(2,'two')",
                     f"CREATE USER ro IDENTIFIED BY '{SENTINEL}' SETTINGS readonly = 1", 'GRANT SELECT ON app.* TO ro',
                     f"CREATE USER rw IDENTIFIED BY '{SENTINEL}'", 'GRANT SELECT, INSERT, ALTER UPDATE, ALTER DELETE ON app.* TO rw',
                     f"CREATE USER adm IDENTIFIED BY '{SENTINEL}'", 'GRANT ALL ON app.* TO adm']:
            sql(name, text)
    _, port = bring_up('ClickHouse', lambda: container(CLICKHOUSE, 8123, {'CLICKHOUSE_USER': 'app', 'CLICKHOUSE_PASSWORD': SENTINEL,
                                                                         'CLICKHOUSE_DEFAULT_ACCESS_MANAGEMENT': '1', 'CLICKHOUSE_DB': 'app'},
                                                                         files=[(logging, '/etc/clickhouse-server/config.d/logging.xml')]),
                       ready, setup)
    return {'engine': 'clickhouse', 'host': '127.0.0.1', 'port': port, 'database': 'app'}


if __name__ == '__main__' and sys.argv[1:] == ['leaked']:
    try:
        print('\n'.join(persistent_leaks()))
    except RuntimeError as error:
        print(f'cannot tell: {error}')
        sys.exit(1)
