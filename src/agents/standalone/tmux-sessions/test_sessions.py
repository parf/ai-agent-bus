import importlib.util
import io
from contextlib import redirect_stdout
import json
import os
from pathlib import Path
import shlex
import shutil
import socket
import subprocess
import tempfile
import time
import unittest
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[3]
spec = importlib.util.spec_from_file_location('sessions_agent', HERE/'sessions.py')
agent = importlib.util.module_from_spec(spec)
spec.loader.exec_module(agent)


class StateHome(unittest.TestCase):
    def test_only_explicit_state_home_overrides_inheritance(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            raw = {'windows': [{'name': 'shell', 'cwd': directory, 'command': 'sh'}]}
            with patch.dict(os.environ, AGENT_BUS_NAME='#tmux-sessions/billing@demo', XDG_STATE_HOME='/inherited'), patch.object(agent.os, 'lstat', side_effect=AssertionError('implicit state discovery')):
                row = agent.configuration(json.dumps(raw))['windows'][0]
                self.assertNotIn('state_home', row)
                self.assertIn('XDG_STATE_HOME=/inherited', agent.window_argv(row, '/bin'))
            row = agent.configuration(json.dumps({**raw, 'state_home': directory}))['windows'][0]
            self.assertEqual(row['state_home'], directory)
            self.assertIn('XDG_STATE_HOME='+directory, agent.window_argv(row, '/bin'))
            for bad in ['relative', str(root/'missing'), 3, '/x\0y', None]:
                with self.subTest(bad=bad), self.assertRaisesRegex(ValueError, 'state_home'):
                    agent.configuration(json.dumps({**raw, 'state_home': bad}))


class DefaultSocket(unittest.TestCase):
    """J214: start never makes a second server on the default socket's path."""
    def setUp(self):
        (ROOT/'tmp').mkdir(exist_ok=True)
        self.temp = tempfile.TemporaryDirectory(dir=ROOT/'tmp', prefix='j214-')
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.path = self.root/'tmux-1001'/'default'
        self.path.parent.mkdir()
        self.calls = []
        self.config = {'session': 'work', 'windows': [{'name': 'tg', 'cwd': str(self.root), 'command': 'sh', 'env': {}}]}
        for name, value in {'default_socket': lambda: self.path, 'SOCKET_WAIT': .5,
                            'user_path': lambda: '/bin',
                            'session_windows': lambda config: self.calls.append('session') or [{'name': 'tg', 'panes': []}],
                            'command': lambda argv: self.fail('tmux was run: ' + ' '.join(argv))}.items():
            p = patch.object(agent, name, value); p.start(); self.addCleanup(p.stop)

    def listen(self):
        server = socket.socket(socket.AF_UNIX); server.bind(str(self.path)); server.listen()
        self.addCleanup(server.close)

    def test_a_present_socket_starts_as_before(self):
        self.listen()
        with patch.object(agent, 'socket_servers', side_effect=AssertionError('looked up servers')), \
             patch.object(agent.os, 'kill', side_effect=AssertionError('signalled')):
            self.assertEqual(agent.start(self.config), 'tg: already running')
        self.assertEqual(self.calls, ['session'])

    def test_a_missing_socket_held_by_a_live_server_is_recreated_then_started(self):
        signals = []
        def kill(pid, sig):
            signals.append((pid, sig)); self.listen()
        with patch.object(agent, 'socket_servers', return_value=[4242]) as found, patch.object(agent.os, 'kill', kill):
            self.assertEqual(agent.start(self.config), 'tg: already running')
        found.assert_called_once_with(str(self.path))
        self.assertEqual(signals, [(4242, agent.signal.SIGUSR1)])
        self.assertEqual(self.calls, ['session'])

    def test_a_missing_socket_with_no_server_starts_as_usual(self):
        # After a reboot nothing holds the path, so the usual start makes the
        # server; nothing is signalled.
        with patch.object(agent, 'socket_servers', return_value=[]) as found, \
             patch.object(agent.os, 'kill', side_effect=AssertionError('signalled')):
            self.assertEqual(agent.start(self.config), 'tg: already running')
        found.assert_called_once_with(str(self.path))
        self.assertEqual(self.calls, ['session'])

    def test_a_new_server_starts_only_when_the_lookup_is_empty(self):
        # A live holder is signalled, never bypassed: if it does not recreate
        # its socket, start fails rather than making a server beside it.
        signals = []
        with patch.object(agent, 'socket_servers', return_value=[4242]), \
             patch.object(agent.os, 'kill', lambda pid, sig: signals.append((pid, sig))), \
             self.assertRaisesRegex(ValueError, 'did not recreate'):
            agent.start(self.config)
        self.assertEqual(signals, [(4242, agent.signal.SIGUSR1)])
        self.assertEqual(self.calls, [])
        self.assertFalse(self.path.exists())

    def test_the_lookup_finds_only_this_persons_server_listening_on_the_path(self):
        proc, path, uid = self.root/'proc', str(self.path), os.getuid()
        (proc/'net').mkdir(parents=True)
        (proc/'net'/'unix').write_text('Num RefCount Protocol Flags Type St Inode Path\n' + ''.join(
            f'0000: 00000002 00000000 {flags} 0001 01 {inode} {where}\n'
            for flags, inode, where in [('00010000', 11, path), ('00000000', 12, path), ('00010000', 13, '/tmp/other'),
                                        ('00010000', 14, path), ('00010000', 15, path)]))
        def process(pid, comm, owner, inode):
            d = proc/str(pid); (d/'fd').mkdir(parents=True)
            (d/'comm').write_text(comm + '\n'); (d/'status').write_text(f'Name:\tx\nUid:\t{owner}\t{owner}\t{owner}\t{owner}\n')
            os.symlink(f'socket:[{inode}]', d/'fd'/'5')
        process(100, 'tmux: server', uid, 11)      # the one
        process(101, 'tmux: server', uid, 12)      # connected, not listening
        process(102, 'tmux: server', uid, 13)      # another path
        process(103, 'tmux: client', uid, 14)      # not a server
        process(104, 'tmux: server', uid + 1, 15)  # another person's
        self.assertEqual(agent.socket_servers(path, proc), [100])


class Sessions(unittest.TestCase):
    def setUp(self):
        (ROOT/'tmp').mkdir(exist_ok=True)
        self.temp = tempfile.TemporaryDirectory(dir=ROOT/'tmp', prefix='windows-')
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.bin = self.root/'bin'; self.bin.mkdir()
        self.socket = self.root/'tmux.sock'
        self.real = shutil.which('tmux', path='/usr/bin:/bin')
        if not self.real:
            self.skipTest('tmux required for command-window checks')
        self.log = self.root/'calls'
        self.script('tmux', '#!/bin/sh\nexec '+self.real+' -S '+shlex.quote(str(self.socket))+' "$@"\n')
        self.script('systemd-run', """#!/usr/bin/python3
import json,os,sys
with open(os.environ['TEST_LOG'],'a') as f: f.write(json.dumps({'args':sys.argv[1:],'env':dict(os.environ)})+'\\n')
args=sys.argv[sys.argv.index('--')+1:]
os.execvp(args[0],args)
""")
        self.script('systemctl', '#!/usr/bin/python3\nimport os\nprint("PATH="+os.environ["PATH"])\n')
        self.env = patch.dict(os.environ, PATH=str(self.bin)+':'+os.environ['PATH'], TEST_LOG=str(self.log),
                              AGENT_BUS_NAME='#tmux-sessions/billing@demo', AGENT_BUS_TOKEN='private-sentinel',
                              AGENT_BUS_CONFIG='private-config', AGENT_BUS_ADDR='private-address', AB_ROLE_OWNER='1')
        self.env.start(); self.addCleanup(self.env.stop)
        self.addCleanup(self.clean_tmux)
        self.wait = patch.object(agent,'READY_WAIT',.05); self.wait.start(); self.addCleanup(self.wait.stop)
        self.grace = patch.object(agent,'STOP_GRACE',.5); self.grace.start(); self.addCleanup(self.grace.stop)
        # These use their own socket; the default-socket guard has its own tests.
        self.guard = patch.object(agent,'ensure_socket',lambda: None); self.guard.start(); self.addCleanup(self.guard.stop)
        self.script('fixture', """#!/usr/bin/python3
import json,os,signal,sys,time
from pathlib import Path
root=Path("""+repr(str(self.root))+""")
def stop(sig,frame):
 (root/('term-'+sys.argv[1])).touch()
 sys.exit(0)
signal.signal(signal.SIGTERM,stop)
(root/('env-'+sys.argv[1]+'.json')).write_text(json.dumps({'env':dict(os.environ),'args':sys.argv[1:],'pid':os.getpid(),'cgroup':Path('/proc/self/cgroup').read_text()}))
(root/('ready-'+sys.argv[1])).touch()
while True: time.sleep(.1)
""")

    def script(self, name, code):
        path=self.bin/name;path.write_text(code);path.chmod(0o755)

    def tmux(self, *args):
        return subprocess.run([self.real,'-S',str(self.socket),*args],capture_output=True,text=True,timeout=5)

    def clean_tmux(self):
        self.tmux('kill-server')
        until=time.monotonic()+3
        while True:
            with socket.socket(socket.AF_UNIX) as connection:
                live=connection.connect_ex(str(self.socket))==0
            if not live:
                self.socket.unlink(missing_ok=True)
                break
            if time.monotonic()>until:
                self.fail('test tmux server did not exit; socket was not removed')
            time.sleep(.01)
        self.assertFalse(self.socket.exists())

    def wait_marker(self, name):
        until = time.monotonic() + 3
        while not (self.root/name).exists():
            if time.monotonic() >= until:
                self.fail('stub did not publish ' + name)
            time.sleep(.01)

    def published(self, name):
        # The stub writes its file in place, so it can exist before it is
        # whole: wait, bounded, until it parses.
        until = time.monotonic() + 3
        while True:
            try:
                return json.loads((self.root/name).read_text())
            except (FileNotFoundError, ValueError):
                if time.monotonic() >= until:
                    self.fail('stub did not publish ' + name)
                time.sleep(.01)

    def dead_before_judged(self):
        # The agent calls a window started if its pane is alive when READY_WAIT
        # ends, cut to .05 here, so under load a command meant to fail could
        # still be starting. Wait, bounded, for the pane to die; the agent's own
        # check still decides.
        judge = agent.wait_ready
        def wait(target):
            until = time.monotonic() + 3
            while self.tmux('display-message','-p','-t',target,'#{pane_dead}').stdout.strip() == '0':
                if time.monotonic() >= until:
                    self.fail('the command meant to fail did not exit')
                time.sleep(.01)
            judge(target)
        return patch.object(agent, 'wait_ready', wait)

    def row(self, name='Main', **updates):
        return {'name':name,'cwd':str(self.root),'command':'exec fixture '+name,**updates}

    def config(self, rows=None, **updates):
        return agent.configuration(json.dumps({'session':'work','windows':rows if rows is not None else [self.row()],**updates}))

    def test_new_shape_default_session_and_strict_validation(self):
        self.assertEqual(agent.configuration('{}'),{'session':'billing','windows':[]})
        row=self.row()
        bad=[{'sessions':[]},{'tag':'old'},{'session':'bad name'},{'session':'x'*33},{'windows':'bad'}]
        for changes in [{'runtime':'claude'},{'args':[]},{'tags':[]},{'window':'old'}, {'name':'bad.name'},
                        {'name':''},{'name':'x'*33},{'cwd':'relative'},{'command':[]},{'command':''},
                        {'command':'x\ny'},{'command':'x\0y'},{'command':'é'*2049}]:
            bad.append({'windows':[{**row,**changes}]})
        bad.extend([{'windows':[row,row]},{'windows':[self.row(str(i)) for i in range(33)]}])
        for update in bad:
            with self.subTest(update=update),self.assertRaises(ValueError):self.config(**update)
        self.assertEqual(self.config([self.row('aZ_09-')])['windows'][0]['name'],'aZ_09-')

    def test_environment_forms_bounds_and_forbidden_values(self):
        text=" # comment\nA='a # b'\nB=\"two words\"\nPATH=/custom/bin\n"
        obj={'A':'a # b','B':'two words','PATH':'/custom/bin'}
        self.assertEqual(agent.environment(text),agent.environment(obj))
        config=self.config([self.row('One',env=text,command='exec '+shlex.quote(str(self.bin/'fixture'))+' One'),self.row('Two',env=obj,command='exec '+shlex.quote(str(self.bin/'fixture'))+' Two')])
        self.assertIn('Two: started',agent.start(config))
        first=self.published('env-One.json')['env']
        second=self.published('env-Two.json')['env']
        self.assertEqual(first,second)
        for env in [{'AGENT_BUS_TOKEN':'x'},{'AB_ROLE_OWNER':'1'},{'A':'x\0y'},{'A':'é'*2049},
                    {'bad-key':'x'},{'A':2},[],3,{f'A{i}':'x' for i in range(65)}]:
            with self.subTest(env=env),self.assertRaises(ValueError):agent.environment(env)
        with self.assertRaisesRegex(ValueError,'line 2'):
            agent.environment('A=1\nPRIVATE_SENTINEL')

    def test_dist_loads_through_real_parser(self):
        # Example paths are portable placeholders. Stub only their existence;
        # every key, bound and command still passes through the real parser.
        with patch.object(agent.Path,'is_dir',lambda p:str(p) in ('/home/me/work','/home/me/work/api')):
            config=agent.configuration((HERE/'config.json.dist').read_text())
        self.assertEqual(config['session'],'work')
        self.assertEqual(len(config['windows']),4)
        self.assertEqual(config['windows'][1]['env']['AGENT_BUS_NAME'],'#codex/work-api')
        self.assertEqual(config['windows'][2]['env'],{'A':'1','B':'2'})

    def test_shell_quoting_home_env_stripping_and_manager_path(self):
        person_path=str(self.bin)+':/only-the-persons-bin:/usr/bin'
        self.script('systemctl','#!/usr/bin/python3\nprint('+repr('PATH='+person_path)+')\n')
        row=self.row(command='exec fixture Main "two words" "$HOME"',env={'VISIBLE':'yes','AGENT_BUS_NAME':'#worker/billing'})
        self.assertEqual(agent.start(self.config([row])),'Main: started')
        saved=self.published('env-Main.json')
        self.assertEqual(saved['args'],['Main','two words',str(Path.home())])
        self.assertEqual(saved['env']['PATH'],person_path)
        self.assertEqual(saved['env']['VISIBLE'],'yes')
        self.assertEqual({k:v for k,v in saved['env'].items() if k.startswith(('AGENT_BUS_','AB_ROLE_'))},{'AGENT_BUS_NAME':'#worker/billing'})
        self.assertNotIn('private-sentinel',json.dumps(saved))
        self.assertEqual((self.root/'env-Main.json').stat().st_mode&0o777,0o644)
        override=self.config([self.row(env={'PATH':'/custom/bin'})])['windows'][0]
        self.assertIn('PATH=/custom/bin',agent.window_argv(override,person_path))

    def test_one_session_idempotent_missing_windows_and_scope(self):
        config=self.config([self.row('First'),self.row('Second')])
        self.assertEqual(agent.start(config,['First']),'First: started')
        first=self.tmux('list-windows','-t','=work','-F','#{window_id} #{window_name}').stdout
        self.assertEqual(agent.start(config),'First: already running\nSecond: started')
        self.assertIn(first.strip(),self.tmux('list-windows','-t','=work','-F','#{window_id} #{window_name}').stdout)
        self.assertEqual(self.tmux('list-sessions','-F','#{session_name}').stdout.strip(),'work')
        self.assertEqual(agent.start(config),'First: already running\nSecond: already running')
        wrappers=[json.loads(line) for line in self.log.read_text().splitlines()]
        self.assertEqual(len(wrappers),1)
        self.assertEqual(wrappers[0]['args'][:5],['--user','--scope','--quiet','--collect','--unit=ab-session-work'])
        self.assertNotIn('private-sentinel',json.dumps(wrappers))

    def test_immediate_exit_failure_preserves_sibling_and_allows_retry(self):
        config=self.config([self.row('Good'),self.row('Bad',command="printf 'fixture command failed'; exit 7")])
        self.assertEqual(agent.start(config,['Good']),'Good: started')
        with self.dead_before_judged():
            result=agent.start(config,['Bad'])
        self.assertIn('Bad: failed: command exited:',result)
        self.assertIn('fixture command failed',result)
        self.assertEqual(self.tmux('list-windows','-t','=work','-F','#{window_name}').stdout.strip(),'Good')
        config['windows'][1]['command']='exec fixture Bad'
        self.assertEqual(agent.start(config,['Bad']),'Bad: started')
        # A failed first/only window removes its empty session, too.
        failed=self.config([self.row('Bad',command='exit 7')],session='empty')
        with self.dead_before_judged():
            self.assertIn(': failed:',agent.start(failed))
        self.assertEqual(self.tmux('has-session','-t','=empty').returncode,1)

    def test_methods_status_and_stop_never_touch_unmanaged_windows(self):
        # Keep the pane's shell alive until its background child handles TERM;
        # otherwise closing the PTY can HUP the child before it writes the marker.
        config=self.config([self.row('Main',command="trap 'wait; exit' TERM; fixture Main & wait"),self.row('Other')])
        self.assertEqual(agent.status(config),'failed: session work absent')
        self.assertEqual(agent.request('start Main',config),'Main: started')
        self.assertEqual(agent.status(config),'degraded: 1/2 windows up; missing Other')
        self.tmux('new-window','-d','-t','=work:','-n','Unmanaged','sleep','60')
        listing=agent.request('list',config)
        self.assertIn('"Main": present; pane alive=yes; pid=',listing)
        self.assertIn('uptime=',listing);self.assertIn('cwd=',listing)
        self.assertIn('"Unmanaged": unmanaged;',listing)
        for method in ('start','stop','restart'):
            with self.subTest(method=method),self.assertRaisesRegex(ValueError,'valid windows: Main, Other'):
                agent.request(method+' Main missing',config)
        self.wait_marker('ready-Main')
        self.assertEqual(agent.request('stop Main',config),'Main: stopped')
        self.wait_marker('term-Main')
        self.assertEqual(self.tmux('list-windows','-t','=work','-F','#{window_name}').stdout.strip(),'Unmanaged')
        self.assertTrue(agent.status(config).startswith('failed: 0/2'))
        self.assertIn('Main: started',agent.request('restart Main',config))
        self.assertEqual(agent.start(config,['Other']),'Other: started')
        self.assertEqual(agent.status(config),'ok: 2/2 windows up')
        output=io.StringIO()
        with patch.dict(os.environ,{'AGENT_BUS_ASK':'status','AGENT_BUS_CONFIG':json.dumps(config),'AB_ROLE_OWNER':''}), patch.object(agent.sys,'argv',['agent','stop Main']),redirect_stdout(output):
            agent.main()
        self.assertEqual(output.getvalue().strip(),'ok: 2/2 windows up')
        self.assertEqual(agent.status(config),'ok: 2/2 windows up')
        self.assertIn('Other: stopped',agent.request('{"method":"stop","windows":["Other"]}',config))
        self.assertEqual(self.tmux('has-session','-t','=work').returncode,0)

    def test_stop_last_window_ends_session_and_socket_cleanup(self):
        config=self.config()
        self.assertEqual(agent.start(config),'Main: started')
        self.assertEqual(agent.stop(config),'Main: stopped')
        self.assertEqual(self.tmux('has-session','-t','=work').returncode,1)
        self.assertEqual(agent.stop(config),'Main: already stopped')
        for body in ('{\"method\":[]}', '{\"method\":\"start\",\"windows\":3}', 'stop Main unknown'):
            with self.subTest(body=body),self.assertRaises(ValueError):agent.request(body,config)
        self.clean_tmux();self.assertFalse(self.socket.exists())

    def test_list_and_status_see_a_dead_pane(self):
        config=self.config()
        self.assertEqual(agent.start(config),'Main: started')
        pane=agent.session_windows(config)[0]['panes'][0]
        agent.signal_window(pane)
        until=time.monotonic()+2
        while time.monotonic()<until and agent.pane_info(pane['id'])[0]['alive']:time.sleep(.01)
        self.assertIn('pane alive=no',agent.list_windows(config))
        self.assertEqual(agent.status(config),'failed: 0/1 windows up; not running Main')

    def test_autostart_is_a_strict_boolean_defaulting_to_false(self):
        self.assertIs(self.config()['windows'][0]['autostart'],False)
        self.assertIs(self.config([self.row(autostart=True)])['windows'][0]['autostart'],True)
        for bad in ('yes',1,0,None,[],'true'):
            with self.subTest(bad=bad),self.assertRaisesRegex(ValueError,r'windows\[0\]\.autostart'):
                self.config([self.row(autostart=bad)])

    def test_only_the_runner_kept_process_takes_the_kept_path(self):
        kept={'AGENT_BUS_TO':'#tmux-sessions','AGENT_BUS_WORK':'/w'}
        cases=[(['sessions.py'],kept,True),
               (['sessions.py','start'],kept,False),                      # a body, even with the runner's names
               (['sessions.py'],{**kept,'AGENT_BUS_MESSAGE_ID':'m1'},False),  # a per-message run, empty body
               (['sessions.py'],{**kept,'AGENT_BUS_ASK':'status'},False),     # an ask run
               (['sessions.py'],{**kept,'AGENT_BUS_ASK':''},False),
               (['sessions.py'],{'AGENT_BUS_WORK':'/w'},False)]               # by hand, no name
        for argv,env,want in cases:
            with self.subTest(argv=argv,env=env),patch.dict(os.environ,env,clear=True),patch.object(agent.sys,'argv',argv):
                self.assertIs(agent.kept(),want)

    def kept_process(self, config, to='#tmux-sessions/billing', **extra):
        # The runner's own launch: no argv, /bin/sh -c exec, AGENT_BUS_TO/WORK/CONFIG, no message.
        env={k:v for k,v in os.environ.items() if not k.startswith(('AGENT_BUS_','AB_ROLE_'))}
        env.update(extra,AGENT_BUS_TO=to,AGENT_BUS_WORK=str(self.root),TMUX_TMPDIR=str(self.root),
                   AGENT_BUS_CONFIG=config if isinstance(config,str) else json.dumps(config),PYTHONDONTWRITEBYTECODE='1')
        process=subprocess.Popen(['/bin/sh','-c','exec '+shlex.quote(str(HERE/'sessions.py'))],env=env,cwd=self.root,
                                 stdin=subprocess.PIPE,stdout=subprocess.PIPE,stderr=subprocess.PIPE,text=True)
        def reap():
            process.stdin.closed or process.stdin.close()
            try:
                process.wait(5)
            except subprocess.TimeoutExpired:
                process.kill();process.wait()
            process.stdout.close();process.stderr.close()
        self.addCleanup(reap)
        return process

    def kept_help(self):
        # The runner names no AGENT_BUS_NAME to the agent: help shows <name>.
        with patch.dict(os.environ,{'AGENT_BUS_NAME':''}):
            return agent.dispatch(HERE,'help')

    def frame(self, process, body, message_id):
        # The frame the runner writes: script.Input(e), the ask stripped.
        process.stdin.write(json.dumps({'message_id':message_id,'from':'#caller','to':'#tmux-sessions/billing','body':body,'at':'2026-12-17T00:00:00Z'})+'\n')
        process.stdin.flush()
        line=self.bounded(process.stdout.readline)
        self.assertTrue(line,'the kept process ended instead of answering; exit '+str(process.poll()))
        answer=json.loads(line)
        self.assertEqual(set(answer),{'message_id','body'})
        self.assertEqual(answer['message_id'],message_id)
        return answer['body']

    def bounded(self, read, seconds=20):
        import threading
        result=[]
        reader=threading.Thread(target=lambda:result.append(read()),daemon=True);reader.start();reader.join(seconds)
        if not result:
            self.fail('the kept process did not answer in time')
        return result[0]

    def windows(self, session='work'):
        return self.tmux('list-windows','-t','='+session,'-F','#{window_name} #{pane_pid}').stdout.split('\n')[:-1]

    def test_kept_process_autostarts_only_missing_opted_in_windows_once_before_requests(self):
        rows=[self.row('Auto',autostart=True),self.row('Manual'),self.row('Running',autostart=True)]
        config=self.config(rows)
        self.assertEqual(agent.start(config,['Running']),'Running: started')
        self.tmux('new-window','-d','-t','=work:','-n','Unmanaged','sleep','60')
        before=self.windows()
        process=self.kept_process({'session':'work','windows':rows})
        # Autostart needs no message: Auto comes up before the first frame is sent.
        self.wait_marker('ready-Auto')
        status=self.frame(process,'','m1')
        self.assertEqual(status,'degraded: 2/3 windows up; missing Manual')
        after=self.windows()
        self.assertEqual([w.split()[0] for w in after].count('Auto'),1,after)
        self.assertNotIn('Manual',[w.split()[0] for w in after])
        for kept in before:
            self.assertIn(kept,after,'a running or unmanaged window was touched')
        # No message makes it autostart again: a stopped Auto stays down through list and status.
        self.assertEqual(self.frame(process,'stop Auto','m2'),'Auto: stopped')
        listing=self.frame(process,'list','m2b')
        self.assertIn('"Unmanaged": unmanaged;',listing)
        self.assertIn('"Auto": missing',listing)
        self.assertEqual(self.frame(process,'','m2c'),'degraded: 1/3 windows up; missing Auto, Manual')
        self.assertNotIn('Auto',[w.split()[0] for w in self.windows()])
        self.assertEqual(self.frame(process,'start Auto','m2d'),'Auto: started')
        self.assertEqual(self.frame(process,'start Manual','m3'),'Manual: started')
        self.assertEqual(self.frame(process,'start','m4'),'Auto: already running\nManual: already running\nRunning: already running')
        self.assertEqual(self.frame(process,'help','m5'),self.kept_help())
        self.assertEqual(self.frame(process,'{"method":"help"}','m6'),self.kept_help())
        self.assertEqual(self.frame(process,'restart nope','m7'),'error: unknown window; valid windows: Auto, Manual, Running')
        self.assertEqual([w.split()[0] for w in self.windows()].count('Auto'),1)
        # Settings changes reach it as SIGHUP: it keeps serving.
        process.send_signal(agent.signal.SIGHUP)
        self.assertEqual(self.frame(process,'','m8'),'ok: 3/3 windows up')
        process.stdin.close()
        self.assertEqual(self.bounded(process.wait),0)
        self.assertEqual(process.stdout.read(),'')

    def test_kept_instance_defaults_its_session_to_the_runner_given_name(self):
        # jsonl.go gives the kept process AGENT_BUS_TO, never AGENT_BUS_NAME; a stray
        # AGENT_BUS_NAME inherited from the runner's own environment does not win.
        rows=[self.row('Auto',autostart=True)]
        for extra in ({},{'AGENT_BUS_NAME':'#runner/alice-user'}):
            with self.subTest(extra=extra):
                process=self.kept_process({'windows':rows},to='#tmux-sessions/ab-dvp@host',**extra)
                self.assertEqual(self.frame(process,'','m1'),'ok: 1/1 windows up')
                self.assertEqual(self.tmux('list-sessions','-F','#{session_name}').stdout.split(),['ab-dvp'])
                self.assertEqual(self.frame(process,'stop','m2'),'Auto: stopped')
        self.assertEqual(agent.configuration('{}','#tmux-sessions/ab-dvp@host')['session'],'ab-dvp')
        self.assertEqual(agent.configuration('{}','#tmux-sessions@host')['session'],'tmux-sessions')

    def test_kept_process_with_no_opt_in_starts_nothing(self):
        process=self.kept_process({'session':'work','windows':[self.row('One'),self.row('Two',autostart=False)]})
        self.assertEqual(self.frame(process,'','m1'),'failed: session work absent')
        self.assertFalse(self.socket.exists(),'autostart reached tmux with nothing opted in')
        self.assertFalse(self.log.exists(),'a session was created with nothing opted in')

    def test_kept_process_reports_autostart_failure_safely_and_recovers(self):
        rows=[self.row('Good',autostart=True),self.row('Bad',autostart=True,command="printf 'secret-output-sentinel'; exit 7")]
        process=self.kept_process({'session':'work','windows':rows})
        status=self.frame(process,'','m1')
        self.assertEqual(status,'degraded: 1/2 windows up; missing Bad; autostart failed Bad')
        listing=self.frame(process,'list','m2')
        bad=[line for line in listing.splitlines() if line.startswith('"Bad"')]
        self.assertEqual(len(bad),1,listing)
        self.assertIn('; autostart failed: command exited:',bad[0])
        self.assertNotIn('autostart failed','\n'.join(l for l in listing.splitlines() if not l.startswith('"Bad"')))
        process.stdin.close();self.bounded(process.wait)
        journal=process.stderr.read()
        self.assertIn('autostart of Bad failed; list shows why',journal)
        self.assertNotIn('secret-output-sentinel',journal)
        self.assertNotIn('Good',journal)

    def test_a_failure_is_cleared_once_the_window_is_up(self):
        config=self.config([self.row('Main',autostart=True)])
        failures={'Main':'command exited: x'}
        self.assertEqual(agent.answer('',config,None,failures),'failed: session work absent; autostart failed Main')
        self.assertIn('autostart failed: command exited: x',agent.answer('list',config,None,failures))
        self.assertEqual(agent.answer('start Main',config,None,failures),'Main: started')
        self.assertEqual(failures,{})
        self.assertEqual(agent.answer('stop',config,None,failures),'Main: stopped')
        self.assertEqual(agent.answer('',config,None,failures),'failed: session work absent')
        # A window someone else brought back hides a recorded failure, too.
        failures['Main']='command exited: x'
        self.assertEqual(agent.start(config),'Main: started')
        self.assertEqual(agent.status(config,failures),'ok: 1/1 windows up')
        self.assertNotIn('autostart failed',agent.list_windows(config,failures))

    def test_kept_process_with_bad_configuration_serves_without_starting(self):
        for raw,why in (('not json','Configuration is not JSON'),
                        (json.dumps({'windows':[{**self.row('Auto'),'autostart':'yes'}]}),'windows[0].autostart: expected true or false')):
            with self.subTest(why=why):
                process=self.kept_process(raw)
                self.assertEqual(self.frame(process,'','m1'),'failed: '+why)
                self.assertEqual(self.frame(process,'start','m2'),'error: '+why)
                self.assertEqual(self.frame(process,'help','m3'),self.kept_help())
                process.stdin.write('not a frame\n{"body":"start"}\n');process.stdin.flush()
                self.assertEqual(self.frame(process,'','m4'),'failed: '+why)
                process.stdin.close();self.assertEqual(self.bounded(process.wait),0)
                journal=process.stderr.read()
                self.assertIn('Configuration is invalid; no window started',journal)
                self.assertEqual(journal.count('a frame without a message_id was dropped'),2)
                self.assertFalse(self.socket.exists())

    @unittest.skipUnless(os.environ.get('AB_SESSIONS_SYSTEMD_CHECK')=='1','real service restart belongs to slow')
    def test_real_user_scope_survives_starter_service_restart(self):
        suffix=str(os.getpid())+'-'+self.root.name[-6:]
        session,unit='check-'+suffix,'agent-bus-windows-check-'+suffix
        self.script('systemd-run','#!/bin/sh\nexec /usr/bin/systemd-run "$@"\n')
        started=self.root/'started';parent=self.root/'parent.py'
        config={'session':session,'windows':[self.row()]}
        parent.write_text('import sys,json,time\nfrom pathlib import Path\nsys.path.insert(0,'+repr(str(HERE))+')\nimport sessions\nsessions.READY_WAIT=.05\nPath('+repr(str(started))+').write_text(sessions.start(sessions.configuration('+repr(json.dumps(config))+')))\ntime.sleep(60)\n')
        self.addCleanup(lambda:subprocess.run(['systemctl','--user','stop','ab-session-'+session+'.scope'],capture_output=True))
        self.addCleanup(lambda:subprocess.run(['sudo','-n','systemctl','stop',unit],capture_output=True))
        result=subprocess.run(['sudo','-n','systemd-run','--quiet','--collect','--unit='+unit,'--uid='+str(os.getuid()),'--property=UMask=0077','--property=KillMode=control-group',
                               '--setenv=PATH='+os.environ['PATH'],'--setenv=TEST_LOG='+str(self.log),'--','/usr/bin/python3',str(parent)],capture_output=True,text=True)
        self.assertEqual(result.returncode,0,result.stderr)
        until=time.monotonic()+5
        while time.monotonic()<until and not started.exists():time.sleep(.02)
        self.assertTrue(started.exists())
        saved=self.published('env-Main.json')
        self.assertIn('/user.slice/',saved['cgroup']);self.assertNotIn(unit,saved['cgroup'])
        restarted=subprocess.run(['sudo','-n','systemctl','restart',unit],capture_output=True,text=True)
        self.assertEqual(restarted.returncode,0,restarted.stderr)
        self.assertTrue(Path('/proc',str(saved['pid'])).exists())
        self.assertEqual(self.tmux('has-session','-t','='+session).returncode,0)
