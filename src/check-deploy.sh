#!/bin/sh
# The local bus's #debug, by its bare name, which finds it however it was
# registered; an explicit target overrides it.
# With no target it also checks that every enabled agent on this bus is read:
# each runner's enabled agents (its own status) and each enabled standalone
# unit (its first-line marker). A crash-looping agent shows no reader.
set -eu
name=${1:-#debug}
rc=0
# Capture errors separately so successful delayed-ack chatter stays hidden.
python3 - "$name" <<'PYTHON' || rc=1
import json,re,subprocess,sys
answer=subprocess.run(['agent-bus','call',sys.argv[1],'--wait','20s','selftest'],capture_output=True,text=True)
if answer.returncode:
    lines=answer.stderr.splitlines()
    print(lines[0] if lines else 'selftest call failed',file=sys.stderr)
    sys.exit(1)
s=answer.stdout
try:
    v=json.loads(s)
    s=v.get('body','') if isinstance(v,dict) else ''
except ValueError: pass
if not isinstance(s,str): s=''
if s: print(s.rstrip())
total=re.search(r'^Checks: ([1-9][0-9]*)$',s,re.MULTILINE)
passed=sum(line.startswith('✅ ') for line in s.splitlines())
sys.exit(0 if total and '❌' not in s and passed==int(total[1]) else 1)
PYTHON
[ $# -gt 0 ] && exit "$rc"
python3 - "${CHECK_DEPLOY_UNIT_DIR:-/etc/systemd/system}" "${CHECK_DEPLOY_SETTLE:-30}" <<'PYTHON' || rc=1
import glob,json,os,re,subprocess,sys,time
unit_dir,settle=sys.argv[1],int(sys.argv[2])
MARK='# agent-bus standalone: '

def bus(*args):
    p=subprocess.run(['agent-bus',*args],capture_output=True,text=True)
    if p.returncode:
        lines=p.stderr.splitlines()
        raise RuntimeError(lines[0] if lines else 'agent-bus '+args[0]+' failed')
    return p.stdout

def body(out):
    v=json.loads(out)
    if isinstance(v,dict) and isinstance(v.get('body'),str):
        v=json.loads(v['body'])
    return v

def standalone():
    # name -> unit, for each standalone unit systemd has enabled
    units={}
    for path in sorted(glob.glob(os.path.join(unit_dir,'agent-bus-*.service'))):
        try:
            with open(path) as f: first=f.readline().rstrip('\n')
        except OSError: continue
        if not first.startswith(MARK): continue
        unit=os.path.basename(path)
        on=subprocess.run(['systemctl','is-enabled',unit],capture_output=True,text=True).stdout.strip()
        if on=='enabled': units[first[len(MARK):]]=unit
    return units

def problems():
    realm=json.loads(bus('status')).get('realm') or ''
    def key(n):  # one record, either spelling
        return n[:-len(realm)-1] if realm and n.endswith('@'+realm) else n
    records=json.loads(bus('ls','--all','--json'))
    readers={key(r['name']):r.get('readers') or 0 for r in records}
    # A record declared down or retired is meant to be unread.
    inactive={key(r['name']) for r in records if r.get('status') in ('down','retired')}
    found,warned=[],[]
    def read(n,where):
        k=key(n)
        if k in inactive: return
        if k not in readers: found.append(f'{n} ({where}): no record')
        elif readers[k]<1: found.append(f'{n} ({where}): no reader')
    runners=[r['name'] for r in records if r.get('kind')=='agent' and key(r['name']) not in inactive and re.fullmatch(r'#runner(/[^@]+)?(@.+)?',r['name'])]
    for rn in runners:
        if readers[key(rn)]<1:
            # A person's user runner runs only while that person's user manager
            # does: unread, it is a warning, never a failed deploy.
            if re.fullmatch(r'#runner/[^@]+-user(@.+)?',rn):
                warned.append(f'⚠ {rn}: user runner not running; its agents unchecked'); continue
            found.append(f'{rn}: runner has no reader'); continue
        try: st=body(bus('call',rn,'--wait','20s','status'))
        except (RuntimeError,ValueError) as e:
            found.append(f'{rn}: status failed: {e}'); continue
        for a in st.get('agents',[]):
            if not a.get('enabled'): continue
            if a.get('state') not in ('running','idle','on demand'):
                found.append(f"{a['name']} (on {rn}): {a.get('state')}"+(f": {a['reason']}" if a.get('reason') else ''))
            else: read(a['name'],'on '+rn)
    for n,unit in standalone().items(): read(n,unit)
    return found,warned

# Only the daemon Owner sees every record: any other caller would read the
# ones hidden from it as missing. The daemon's own #bus record is the Owner's
# and readable by everyone, so its owner names who must run this.
try:
    you=json.loads(bus('status')).get('you')
    owner=json.loads(bus('ls','#bus','--json')).get('owner')
except (RuntimeError,ValueError,AttributeError) as e:
    print(f'❌ cannot tell who the Owner is: {e}'); sys.exit(1)
if not owner or you!=owner:
    if os.environ.get('AGENT_BUS_SESSION_FILE'):  # a session's shell: no command for acting as the Owner
        print(f'❌ the readers check needs the Owner{", "+owner if owner else ""}: ask them to run it. If you are the Owner, use a terminal of your own.')
    else: print(f'❌ the readers check needs the Owner: run as {owner or "the daemon Owner"} (env -u AGENT_BUS_SESSION_FILE -u AGENT_BUS_TOKEN src/check-deploy.sh)')
    sys.exit(1)
deadline=time.monotonic()+settle
while True:
    try: found,warned=problems()
    except (RuntimeError,ValueError) as e: found,warned=[f'cannot list the bus: {e}'],[]
    if not found or time.monotonic()>=deadline: break
    time.sleep(3)
for line in warned: print(line)
if found:
    print('❌ enabled but not read:')
    for line in found: print('  '+line)
    sys.exit(1)
print('✅ every enabled agent is read')
PYTHON
exit "$rc"
