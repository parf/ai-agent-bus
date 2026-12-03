#!/usr/bin/env python3
"""Runs only inside install-md-container.sh's disposable systemd container.

The Install, Check, Try it and Update commands are the fenced blocks of INSTALL.md itself, run as printed by an
ordinary user with sudo; the only things this fixture adds are the prerequisites the document lists (git, Go with
gcc, Bun at /usr/bin/bun, an SSH key) and the redirection of the document's GitHub URL to this commit.
"""
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import time
import unittest

DOC = Path('/fixture/INSTALL.md')
CHECKOUT = Path('/usr/local/src/ai-agent-bus')
USER = 'dev'
ENV = {'PATH': '/opt/go/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin', 'HOME': f'/home/{USER}', 'USER': USER,
       'GOFLAGS': '-mod=mod', 'GOPROXY': 'off', 'GOMODCACHE': '/gomod', 'GOCACHE': '/tmp/gocache', 'GOTOOLCHAIN': 'local',
       'BUN_INSTALL_CACHE_DIR': '/bun-cache', 'CGO_ENABLED': '1', 'LANG': 'C.UTF-8'}


FENCE = re.compile(r' {0,3}(`{3,}|~{3,})(.*)$')


def headings(text):
    """(level, words, start, end) of each heading line, levels 1-6, skipping the lines inside a code fence: a shell
    comment such as `# Install` is not a heading."""
    found, fence, at = [], '', 0
    for line in text.splitlines(keepends=True):
        bare = line.rstrip('\n')
        marker = FENCE.match(bare)
        if fence:
            if marker and marker.group(1)[0] == fence[0] and len(marker.group(1)) >= len(fence) and not marker.group(2).strip():
                fence = ''
        elif marker:
            fence = marker.group(1)
        else:
            heading = re.match(r'(#{1,6}) (.+?)\s*$', bare)
            if heading:
                found.append((len(heading.group(1)), heading.group(2), at, at + len(line)))
        at += len(line)
    return found


def blocks(heading, text=None):
    """The fenced sh blocks under the heading named `heading`, in order, exactly as the document prints them. The
    heading is found by its words at whatever level the document gives it, and must be there once; its section ends
    at the next heading of the same or a higher level."""
    text = DOC.read_text() if text is None else text
    marks = headings(text)
    starts = [mark for mark in marks if mark[1] == heading]
    if len(starts) != 1:
        raise AssertionError(f'INSTALL.md needs one "{heading}" heading; found {len(starts)}')
    level, _, _, body = starts[0]
    end = next((start for other, _, start, _ in marks if start >= body and other <= level), len(text))
    found = re.findall(r'```sh\n(.*?)```', text[body:end], re.S)
    if not found:
        raise AssertionError(f'"{heading}" has no sh block')
    return found


def try_blocks(found):
    commands = [block for block in found if 'agent-bus' in block]
    assert len(commands) == 2, f'INSTALL.md "Try it" needs exactly two agent-bus sh blocks (serve, call); found {len(commands)}'
    return commands


class DocumentBlocks(unittest.TestCase):
    def test_try_it_accepts_the_serve_and_call_blocks(self):
        self.assertEqual(try_blocks(['agent-bus serve', 'echo prerequisite', 'agent-bus call']), ['agent-bus serve', 'agent-bus call'])

    def test_third_agent_bus_block_names_the_document_problem(self):
        with self.assertRaisesRegex(AssertionError, 'Try it.*exactly two agent-bus sh blocks.*found 3'):
            try_blocks(['agent-bus serve', 'agent-bus call', 'agent-bus status'])

    def test_a_heading_is_found_at_its_own_level_and_ends_at_the_next_of_that_level(self):
        # J161: the checkout's Install and Update are "####" under "### Contributor checkout"; Check is "###".
        doc = ('### Check\n```sh\ncheck\n```\n### Contributor checkout\n'
               '#### Install\n```sh\ninstall\n```\n#### Update\n```sh\nupdate\n```\n## Technical details\n```sh\nnot\n```\n')
        self.assertEqual(blocks('Check', doc), ['check\n'])
        self.assertEqual(blocks('Install', doc), ['install\n'])
        self.assertEqual(blocks('Update', doc), ['update\n'])

    def test_a_missing_or_repeated_heading_names_the_document_problem(self):
        with self.assertRaisesRegex(AssertionError, 'one "Install" heading; found 0'):
            blocks('Install', '### Update an installed release\n```sh\nx\n```\n')
        with self.assertRaisesRegex(AssertionError, 'one "Install" heading; found 2'):
            blocks('Install', '### Install\n```sh\na\n```\n#### Install\n```sh\nb\n```\n')

    def test_a_level_one_heading_is_found(self):
        self.assertEqual(blocks('Install', '# Install\n```sh\ni\n```\n# Update\n```sh\nu\n```\n'), ['i\n'])

    def test_a_hash_line_inside_a_fence_is_neither_a_heading_nor_a_section_end(self):
        doc = '#### Install\n```sh\n# Install\n#### note\nmake\n```\n#### Update\n```sh\nu\n```\n'
        self.assertEqual(blocks('Install', doc), ['# Install\n#### note\nmake\n'])
        self.assertEqual(blocks('Update', doc), ['u\n'])


def as_user(script, timeout=300):
    """The block through `bash -e`, as the unprivileged user: a failing command ends it, as at a terminal with set -e.
    A block that outlasts `timeout` fails the check: its whole process group is killed, since a grandchild holding the
    output pipe would otherwise keep the run waiting after the child was killed."""
    proc = subprocess.Popen(['runuser', '-u', USER, '--', 'env', '-i', *[f'{k}={v}' for k, v in ENV.items()],
                             'bash', '-euo', 'pipefail', '-c', script],
                            stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, cwd=f'/home/{USER}', start_new_session=True)
    try:
        out, err = proc.communicate(timeout=timeout)
    except subprocess.TimeoutExpired:
        os.killpg(proc.pid, 9)
        out, err = proc.communicate(timeout=5)
        raise AssertionError(f'a block ran longer than {timeout}s and was killed:\n{script}\n--- stdout\n{out[-1500:]}\n--- stderr\n{err[-1500:]}')
    return subprocess.CompletedProcess(proc.args, proc.returncode, out, err)


class InstallFromACheckout(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        if not Path('/run/.containerenv').exists() or os.geteuid() != 0:
            raise AssertionError('refusing outside the rootless disposable container')
        run = lambda *a: subprocess.run(a, check=True, capture_output=True, text=True, timeout=20)
        run('useradd', '-m', '-s', '/bin/bash', USER)
        Path(f'/etc/sudoers.d/{USER}').write_text(f'{USER} ALL=(ALL) NOPASSWD: ALL\n')
        Path(f'/etc/sudoers.d/{USER}').chmod(0o440)
        # The prerequisites the document lists: Bun at /usr/bin/bun, an SSH key for the first user.
        run('install', '-m', '0755', '/opt/bun/bun', '/usr/bin/bun')
        run('runuser', '-u', USER, '--', 'ssh-keygen', '-q', '-t', 'ed25519', '-N', '', '-f', f'/home/{USER}/.ssh/id_ed25519')
        # The document clones GitHub; this container serves it this commit instead of reaching the network.
        run('git', 'config', '--system', 'url./source.git.insteadOf', 'https://github.com/parf/ai-agent-bus')
        run('git', 'config', '--system', '--add', 'safe.directory', '*')
        run('git', 'config', '--system', 'user.name', 'fixture')
        run('git', 'config', '--system', 'user.email', 'fixture@install-md.test')
        print('INSTALL.md sha256=' + hashlib.sha256(DOC.read_bytes()).hexdigest(), flush=True)
        cls.install, = blocks('Install')
        cls.check, = blocks('Check')
        cls.try_serve, cls.try_call = try_blocks(blocks('Try it'))
        cls.update, = blocks('Update')

    def sh(self, script, **kw):
        done = as_user(script, **kw)
        return done

    def test_1_the_install_block_builds_and_sets_up_a_node(self):
        done = self.sh(self.install)
        self.assertEqual(done.returncode, 0, f'the Install block failed:\n{done.stdout[-1500:]}\n{done.stderr[-2500:]}')
        for program in ('agent-busd', 'agent-bus', 'agent-bus-runner'):
            self.assertTrue(os.access(CHECKOUT / 'src' / program, os.X_OK), f'src/{program} was not built')
        self.assertTrue(Path('/usr/local/bin/agent-bus').is_symlink(), 'git-install.sh did not link agent-bus into /usr/local/bin')
        self.assertEqual(os.readlink('/usr/local/bin/agent-bus'), str(CHECKOUT / 'src/agent-bus'))

    def test_2_the_check_block_finds_both_services_active(self):
        done = self.sh(self.check)
        self.assertEqual(done.returncode, 0, done.stdout[-800:] + done.stderr[-800:])
        self.assertEqual(done.stdout.split()[-2:], ['active', 'active'], done.stdout[-400:])

    def test_3_the_try_it_blocks_serve_a_script_and_answer_a_call(self):
        self.assert_documented_call()

    def assert_documented_call(self):
        version = self.sh('agent-bus --version')
        self.assertEqual(version.returncode, 0, version.stderr)
        want = (CHECKOUT / 'src/internal/version/VERSION').read_text().strip()
        self.assertEqual(version.stdout.splitlines()[0], want, 'the installed agent-bus is not this checkout\'s version')
        self.assertRegex(version.stdout, r'build_info: dev@', 'the build carries no stamp from the build.sh the document runs')
        print('Installed CLI: ' + version.stdout.strip(), flush=True)
        server = subprocess.Popen(['runuser', '-u', USER, '--', 'env', '-i', *[f'{k}={v}' for k, v in ENV.items()],
                                   'bash', '-euo', 'pipefail', '-c', self.try_serve],
                                  stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, cwd=f'/home/{USER}', start_new_session=True)
        def stop_server():
            if server.poll() is None:
                os.killpg(server.pid, 15)
            try:
                return server.communicate(timeout=5)
            except subprocess.TimeoutExpired:
                os.killpg(server.pid, 9)
                return server.communicate(timeout=5)
        self.addCleanup(stop_server)
        reply = None
        for _ in range(6):
            done = self.sh(self.try_call, timeout=40)
            if done.returncode == 0 and done.stdout.strip():
                reply = done.stdout
                break
            if server.poll() is not None:
                out, err = stop_server()
                self.fail(f'the served script exited: {out} {err}')
            time.sleep(1)
        out, err = stop_server()
        self.assertIsNotNone(reply, f'the call block never got an answer: [{done.stdout}] [{done.stderr}] server: {out} {err}')
        print('Documented call: ' + reply.strip(), flush=True)
        body = json.loads(reply.strip().splitlines()[-1])
        self.assertEqual((body['from'], body['body']), ('#hi', 'hi: ping'))

    def test_4_the_update_block_pulls_builds_and_restarts(self):
        marker = 'UPDATED-BY-THE-FIXTURE'
        # A newer commit in the served repository, so that an update that does not pull cannot pass.
        work = Path('/tmp/source-work')
        # Capture the mounted repository's state at the operation that once failed.
        # No retry: a missing live mount is a fixture failure, not a transient success.
        diagnostics = []
        for command in (['ls', '-ld', '/source.git'], ['git', '-C', '/source.git', 'rev-parse', 'HEAD'], ['findmnt', '/source.git'], ['id', '-u']):
            result = subprocess.run(command, capture_output=True, text=True, timeout=20)
            diagnostics.append(f'{command!r} rc={result.returncode}\n{result.stdout}{result.stderr}')
        state = '\n'.join(diagnostics)
        print('Update source preflight:\n' + state, flush=True)
        clone = subprocess.run(['git', 'clone', '-q', '/source.git', str(work)], capture_output=True, text=True, timeout=20)
        self.assertEqual(clone.returncode, 0, 'fixture source clone failed (no retry):\n' + state + '\n' + clone.stdout + clone.stderr)
        (work / 'UPDATE_MARKER').write_text(marker + '\n')
        subprocess.run(['git', '-C', str(work), 'add', 'UPDATE_MARKER'], check=True, timeout=20)
        subprocess.run(['git', '-C', str(work), 'commit', '-q', '-m', 'a newer commit'], check=True, timeout=20)
        subprocess.run(['git', '-C', str(work), 'push', '-q', 'origin', 'HEAD'], check=True, timeout=20)
        before = subprocess.run(['systemctl', 'show', '-P', 'ActiveEnterTimestampMonotonic', 'agent-busd'], capture_output=True, text=True, timeout=10).stdout
        done = self.sh(self.update)
        self.assertEqual(done.returncode, 0, f'the Update block failed:\n{done.stdout[-1000:]}\n{done.stderr[-2500:]}')
        self.assertTrue((CHECKOUT / 'UPDATE_MARKER').is_file(), 'the update did not pull the newer commit')
        self.assertEqual((CHECKOUT / 'UPDATE_MARKER').read_text().strip(), marker, 'the update did not pull the newer commit')
        after = subprocess.run(['systemctl', 'show', '-P', 'ActiveEnterTimestampMonotonic', 'agent-busd'], capture_output=True, text=True, timeout=10).stdout
        self.assertNotEqual(before, after, 'agent-busd was not restarted')
        for _ in range(100):
            services = subprocess.run(['systemctl', 'is-active', '--quiet', 'agent-busd', 'agent-bus-web'], timeout=10)
            if services.returncode == 0:
                break
            time.sleep(0.2)
        self.assertEqual(services.returncode, 0, 'updated services did not both become active')
        # systemd's active state precedes the child's restored per-user sockets.
        # Poll the real CLI with a deadline instead of assuming it is ready now.
        deadline = time.monotonic() + 15
        status = self.sh('agent-bus status', timeout=3)
        while status.returncode != 0 and time.monotonic() < deadline:
            time.sleep(0.1)
            status = self.sh('agent-bus status', timeout=3)
        self.assertEqual(status.returncode, 0, 'updated CLI did not become ready: ' + status.stderr)
        # Keep the final version and call proof after Update too.
        self.assert_documented_call()


if __name__ == '__main__':
    unittest.main(verbosity=2)
