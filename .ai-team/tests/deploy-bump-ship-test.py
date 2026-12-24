#!/usr/bin/env python3
"""The ship list of .ai-team/deploy-bump.sh against the packages as they are really built. The pack's package.sh runs once into
tmp/; for every bundled agent each file its package is made of must be on the list, and each listed file must be in the package.
Run: python3 -B .ai-team/tests/deploy-bump-ship-test.py   (needs bun and the node_modules of src/clients/typescript; about 5 s;
downloads nothing: #db is packaged without its drivers). Both sides are read from the checkout as it stands, committed or not."""
import glob, json, modulefinder, os, re, shutil, subprocess, sys, tempfile
from pathlib import Path
ROOT = Path(__file__).resolve().parents[2]
AGENTS = ROOT / 'src/agents'
# In packages and never counted, the agent's own changelog included: whatever else a package holds must be on the list.
UNCOUNTED = {'LICENSE.md', 'licenses/NOTICE.md', 'src/clients/LICENSE.md', 'src/internal/version/VERSION', 'src/agents/VERSION'}
# Listed because they decide what the package holds, without being in it.
DECIDE = {'package.sh', 'package-tree.sh', 'requirements.txt'}
os.makedirs(ROOT / 'tmp', exist_ok=True)
tmp = Path(tempfile.mkdtemp(prefix='deploy-bump-ship.', dir=ROOT / 'tmp'))
def run(*argv, **more):
    done = subprocess.run([str(a) for a in argv], capture_output=True, text=True, **more)
    if done.returncode:
        sys.exit(f'{argv}: exit {done.returncode}\n{done.stderr[-2000:]}')
    return done.stdout
def inside(names):
    """The checkout's files among a bundle's inputs; for a package from outside, the two files that fix its version."""
    found = set()
    for name in names:
        outside = re.search(r'(?:^|/)(src/.*?)/node_modules/', name)
        found |= {f'{outside[1]}/package.json', f'{outside[1]}/bun.lock'} if outside else {name} if not name.startswith('..') else set()
    return found
def sources(rel, package):
    """The checkout's files a built package is made of; a copied file must be equal to its source."""
    found = set()
    for path in (p for p in package.rglob('*') if p.is_file()):
        name = str(path.relative_to(package))
        if path.suffix == '.js':
            meta = tmp / f'{path.stem}.meta.json'
            run('bun', 'build', AGENTS / rel / f'{path.stem}.ts', '--target=bun', f'--metafile={meta}', '--outfile', tmp / path.name, cwd=ROOT)
            found |= inside(os.path.relpath(ROOT / n, ROOT) for n in json.loads(meta.read_text())['inputs'])
            continue
        source = f'src/{name[8:]}' if name.startswith('support/') else name if name in UNCOUNTED else f'src/agents/{rel}/{name}'
        if (ROOT / source).read_bytes() != path.read_bytes() and not (name == 'agent.json' and list(package.glob('*.js'))):
            sys.exit(f'{path} is not {source}')
        found.add(source)
    return found
def loaded(folder):
    """What the scripts that run from the checkout import from it, as Python's own module finder sees it: late imports too."""
    finder = modulefinder.ModuleFinder([str(folder), str(tmp / 'pack/agents/shared'), str(tmp / 'pack/clients/python')])
    for script in sorted(p for p in folder.glob('*.py') if p.name != 'install.py'):
        finder.run_script(str(script))
    found = {f'src/{Path(m.__file__).relative_to(tmp / "pack")}' for m in finder.modules.values() if m.__file__}
    # The pack holds the client whole, whichever of its modules a script needs.
    client = {f'src/clients/python/agent_bus/{p.name}' for p in (tmp / 'pack/clients/python/agent_bus').glob('*.py')}
    return found | client if found & client else found
fails = 0
try:
    (tmp / 'bin').mkdir()
    (tmp / 'bin/python3').write_text(f'#!/bin/sh\ncase "$*" in *"-m pip"*|*support/lib*) exit 0 ;; esac\nexec {sys.executable} "$@"\n')
    (tmp / 'bin/python3').chmod(0o755)
    env = {**os.environ, 'PATH': f'{tmp / "bin"}:{os.environ["PATH"]}'}
    run('bash', AGENTS / 'package.sh', tmp / 'pack', env=env)
    for manifest in sorted(p for p in AGENTS.rglob('agent.json') if 'node_modules' not in p.parts):
        rel = str(manifest.parent.relative_to(AGENTS))
        pack, own, want = tmp / 'pack/agents' / rel, tmp / 'own' / rel, set()
        # The pack holds what its agents' own packagers build; it lacks #discord, and has the standalone agents as scripts to install.
        if (manifest.parent / 'package.sh').is_file() and (rel.startswith('standalone/') or not pack.is_dir()):
            own.parent.mkdir(parents=True, exist_ok=True)
            run('bash', manifest.parent / 'package.sh', own, env=env)
            want |= sources(rel, own)
        if pack.is_dir():
            want |= sources(rel, pack)
        if rel.startswith('standalone/'):
            want |= {'src/agents/standalone/install.py'} | loaded(pack)
        listed = run('bash', '.ai-team/deploy-bump.sh', f'--ship={rel}', cwd=ROOT).split()
        have = set()
        for name in listed:
            path = ROOT / name
            have |= {str(Path(p).relative_to(ROOT)) for p in (path.rglob('*') if path.is_dir() else map(Path, glob.glob(str(path)))) if p.is_file() and '__pycache__' not in p.parts}
        want = {n for n in want if n not in UNCOUNTED and Path(n).name not in DECIDE | {'CHANGELOG.md'}}
        have = {n for n in have if Path(n).name not in DECIDE | {'CHANGELOG.md'}}
        fails += want != have
        print(f'{"ok  " if want == have else "FAIL"} {rel}: {len(have)} files' + (f'; listed, not in the package: {sorted(have - want)}; in the package, not listed: {sorted(want - have)}' if want != have else ''))
finally:
    shutil.rmtree(tmp)
print('ALL OK' if not fails else f'{fails} FAILED'); sys.exit(1 if fails else 0)
