<?php
// The shared state, identity and refusal vectors (src/testdata/client-conformance:
// kv, locks, schedule, identity, refusals; not bigfile) through this client. Required by run.php,
// which supplies check(), thrown(), fake(), client() and the daemon.
declare(strict_types=1);

require_once __DIR__ . '/event_log_example.php';
require_once __DIR__ . '/event_subscription_example.php';

use AgentBus\{Bus, Kind, How, Op, Refusal, BusException, CallOptions, ConsumeOptions, Answer, Message, SendOptions, ServeOptions};

/** The shared rows of one vector file, with the fixture names mapped to this daemon's. */
function vectorRows(string $file, array $names = []): array
{
    $base = getenv('AB_CLIENT_CONFORMANCE_CASES') ?: __DIR__ . '/../../../testdata/client-conformance';
    $rows = json_decode(strtr((string) file_get_contents("$base/$file.json"), $names), true);
    check("the shared $file vectors are not empty", is_array($rows) && $rows !== []);
    return $rows;
}

function vectorBytes(array $step): string
{
    if (isset($step['repeat'])) { return str_repeat($step['repeat']['text'], $step['repeat']['count']); }
    if (isset($step['value_b64'])) { return base64_decode($step['value_b64'], true); }
    return $step['value'] ?? '';
}

/**
 * The Go fixture daemon (memory-backed, like the other clients' state vectors use), one per case so no case depends on
 * another and a 10,000-name fill costs memory, not SQLite. [process, pipes, info] with info = {addr, tokens}.
 */
function vectorFixture(array $args = []): array
{
    $binary = getenv('AB_CLIENT_FIXTURE') ?: '';
    $cwd = null;
    $cmd = [$binary];
    if ($binary === '') { $cmd = ['go', 'run', './clients/fixture']; $cwd = __DIR__ . '/../../..'; }
    $proc = proc_open(array_merge($cmd, $args), [0 => ['pipe', 'r'], 1 => ['pipe', 'w'], 2 => STDERR], $pipes, $cwd);
    check('the Go fixture daemon starts', is_resource($proc));
    $info = json_decode((string) fgets($pipes[1]), true);
    check('the fixture daemon announced its address and tokens', is_array($info) && isset($info['addr'], $info['tokens']));
    return [$proc, $pipes, $info];
}

function vectorFixtureStop(array $fixture): void
{
    [$proc, $pipes] = $fixture;
    fclose($pipes[0]);
    fclose($pipes[1]);
    proc_close($proc);
}

/** Runs $call under the step's expected refusal. [true, result] when it was meant to succeed; [false, null] after a matched refusal. */
function vectorStep(string $at, array $step, callable $call): array
{
    $want = $step['expect']['refused'] ?? null;
    $e = null; $result = null;
    try { $result = $call(); } catch (Throwable $t) { $e = $t; }
    if ($want === null) {
        check($at, $e === null, $e ? get_class($e) . ': ' . $e->getMessage() : '');
        return [$e === null, $result];
    }
    $ok = $e instanceof BusException;
    if ($ok && is_array($want)) {
        $ok = $e instanceof Refusal && $e->status() === $want['status']
            && (!isset($want['message_has']) || str_contains($e->getMessage(), $want['message_has']));
    }
    check("$at: refused as expected", $ok, $e ? get_class($e) . ' ' . $e->getMessage() : 'it succeeded');
    return [false, null];
}

section('self call with reply before ACK', function () {
    foreach (vectorRows('self-call') as $case) {
        ['topic' => $topic, 'acked' => $acked] = $case['reply_before_ack'];
        ['to' => $to, 'body' => $body] = $case['request'];
        $fixture = vectorFixture(['--reply-first', $topic]);
        try {
            $ready = $fixture[2];
            $svc = Bus::connect($ready['addr'], $ready['tokens'][$to], $to, 2.0);
            $out = null; $handled = [];
            $svc->send($to, '', new SendOptions('self-trigger', 'self-trigger'));
            $svc->serve(function (Message $m) use ($svc, $to, $topic, $body, $case, &$out, &$handled) {
                if ($m->topic === 'self-trigger') {
                    $out = $svc->call($to, $body, new CallOptions(5, $topic));
                    return null;
                }
                $handled[] = [$m->id, $m->body];
                return $case['answer'];
            }, new ServeOptions(maxMessages: 1, poll: 1));
            $state = json_decode((string) file_get_contents($ready['addr'] . '/fixture/held-ack', false,
                stream_context_create(['http' => ['timeout' => 2]])), true, flags: JSON_THROW_ON_ERROR);
            $id = $case['id'];
            $want = $case['expected'];
            check("$id: real reply delivered while its correlated ACK was held", $out instanceof Answer
                && $state['reply']['message_id'] === $out->message->id && $state['ack']['receipt'] === 'ack'
                && $state['ack']['message_id'] !== '' && $state['ack']['re'] === $out->message->re);
            check("$id: one handler ran, and the reply names its request", $out instanceof Answer
                && $handled === [[$out->message->re, $body]] && $out->message->body === $want['body']
                && $out->message->from === $want['from'] && $out->message->to === $want['to']
                && $out->message->topic === $topic);
            check("$id: retained the ACK before returning the reply", $out instanceof Answer && $out->acked === $acked,
                $out instanceof Answer ? 'acked=' . json_encode($out->acked) : 'no answer');
        } finally {
            vectorFixtureStop($fixture);
        }
    }
});

section('shared kv vectors', function () {
    foreach (vectorRows('kv') as $n => $case) {
        $fixture = vectorFixture();
        $info = $fixture[2];
        $me = Bus::connect($info['addr'], $info['tokens']['owner@fixture'], 'owner@fixture', 10.0);
        $record = 'jobs@fixture';
        $kv = $me->record($record)->kv;
        foreach ($case['steps'] as $i => $step) {
            $at = "{$case['id']} step $i {$step['op']} " . ($step['name'] ?? '');
            $expect = $step['expect'] ?? [];
            $kind = Kind::from($step['kind'] ?? 'string');
            switch ($step['op']) {
                case 'set':
                    $value = match ($kind) {
                        Kind::Int => (int) $step['value'],
                        Kind::Json => json_decode($step['value']),
                        Kind::String => vectorBytes($step),
                    };
                    vectorStep($at, $step, fn() => $kv->set($step['name'], $value, $kind, How::from($step['how'] ?? 'set')));
                    break;
                case 'get':
                    [$ok, $got] = vectorStep($at, $step, fn() => $kv->get($step['name'], $kind));
                    if (!$ok) { break; }
                    if (isset($expect['value_b64'])) { $same = base64_encode($got) === $expect['value_b64']; }
                    elseif (isset($expect['length'])) { $same = strlen($got) === $expect['length']; }
                    elseif (array_key_exists('json', $expect)) { $same = json_decode(json_encode($got), true) == $expect['json']; }
                    elseif ($kind === Kind::Int) { $same = (string) $got === $expect['value']; }
                    else { $same = $got === $expect['value']; }
                    check("$at: reads back", $same, is_string($got) ? substr($got, 0, 60) : json_encode($got));
                    break;
                case 'fill':
                    $failed = null;
                    for ($k = 0; $k < $step['count'] && $failed === null; $k++) {
                        try { $kv->set($step['prefix'] . $k, 'v', $kind, How::Add); } catch (Throwable $t) { $failed = "$k: " . $t->getMessage(); }
                    }
                    check("$at: {$step['count']} names", $failed === null, (string) $failed);
                    break;
                case 'delete':
                    [$ok, $got] = vectorStep($at, $step, fn() => $kv->delete($step['name'], $kind));
                    if ($ok) { check("$at: deleted flag", $got === $expect['deleted'], var_export($got, true)); }
                    break;
                case 'inc':
                    [$ok, $got] = vectorStep($at, $step, fn() => $kv->inc($step['name'], (int) $step['by']));
                    if ($ok && isset($expect['value'])) { check("$at: counter", (string) $got === $expect['value'], (string) $got); }
                    break;
                case 'json':
                    $ops = array_map(fn($o) => match ($o['op']) {
                        'push' => Op::push($o['key'], $o['value']),
                        'unshift' => Op::unshift($o['key'], $o['value']),
                        'set' => Op::set($o['key'], $o['value']),
                        'inc' => Op::inc($o['key'], (int) $o['value']),
                        'unset' => Op::unset($o['key']),
                        'shift' => Op::shift($o['key']),
                        'pop' => Op::pop($o['key']),
                        'add_to_set' => Op::addToSet($o['key'], $o['value']),
                        'remove_from_set' => Op::removeFromSet($o['key'], $o['value']),
                    }, $step['ops']);
                    [$ok, $got] = vectorStep($at, $step, fn() => $kv->json($step['name'], ...$ops));
                    if ($ok && isset($expect['changed'])) {
                        check("$at: changed flags", array_map(fn($r) => $r->changed, $got) === $expect['changed'], json_encode($got));
                    }
                    break;
                default:
                    check("$at: known op", false, $step['op']);
            }
        }
        vectorFixtureStop($fixture);
    }
});

section('shared schedule vectors', function () {
    foreach (vectorRows('schedule') as $case) {
        $fixture = vectorFixture();
        $info = $fixture[2];
        $owner = Bus::connect($info['addr'], $info['tokens']['owner@fixture'], 'owner@fixture', 10.0);
        $worker = Bus::connect($info['addr'], $info['tokens']['#worker@fixture'], '#worker@fixture', 10.0);
        $sched = $owner->record('jobs@fixture')->schedules;
        $id = '';
        foreach ($case['steps'] as $i => $step) {
            $op = $step['op'];
            $at = "{$case['id']} step $i $op";
            $expect = $step['expect'] ?? [];
            if ($op === 'inbox') {
                check("$at: as worker", ($step['as'] ?? '') === 'worker');
                $m = $worker->consume(new ConsumeOptions(wait: 5));
                $seen = $m ? ['from' => $m->from, 'topic' => $m->topic, 'tag' => $m->tag, 'body' => $m->body] : [];
                foreach ($expect as $k => $want) { check("$at: $k", ($seen[$k] ?? null) === $want, json_encode($seen)); }
                continue;
            }
            $spec = fn(callable $f) => $f($step['target'] ?? '', $step['body'] ?? '', expr: $step['expr'] ?? null,
                in: $step['in'] ?? null, at: $step['at'] ?? null);
            $call = match ($op) {
                'add' => fn() => $spec(fn(...$a) => $sched->add(...$a))['schedule'],
                'edit' => fn() => $spec(fn(...$a) => $sched->edit($id, ...$a)),
                'get' => fn() => $sched->get($id),
                'enable' => fn() => $sched->enable($id),
                'disable' => fn() => $sched->disable($id),
                'run' => fn() => $sched->run($id),
                'delete' => fn() => $sched->delete($id),
                'list' => fn() => !empty($step['all']) ? $owner->schedules() : $sched->list(),
                default => null,
            };
            if ($call === null) { check("$at: known op", false, $op); continue; }
            [$ok, $got] = vectorStep($at, $step, $call);
            if (!$ok) { continue; }
            switch ($op) {
                case 'list':
                    $want = array_map(fn($w) => $w === '$schedule' ? $id : $w, $expect['ids']);
                    check("$at: ids", array_column($got, 'id') === $want, json_encode(array_column($got, 'id')));
                    break;
                case 'run':
                    check("$at: outcome", $got['outcome'] === $expect['outcome'], json_encode($got));
                    break;
                case 'delete':
                    check("$at: deleted", $got === $expect['deleted'], var_export($got, true));
                    break;
                default:
                    if ($op === 'add') { $id = $got['id']; }
                    foreach ($expect as $k => $want) {
                        $value = $k === 'outcomes' ? array_column($got['outcomes'] ?? [], 'outcome') : ($got[$k] ?? null);
                        check("$at: $k", $value === $want, json_encode($value));
                    }
            }
        }
        vectorFixtureStop($fixture);
    }
});

section('shared lock vectors', function () {
    foreach (vectorRows('locks') as $n => $case) {
        $fixture = vectorFixture();
        $info = $fixture[2];
        $worker = '#worker@fixture';
        $me = Bus::connect($info['addr'], $info['tokens']['owner@fixture'], 'owner@fixture', 10.0);
        $buses = ['owner' => $me, 'worker' => Bus::connect($info['addr'], $info['tokens'][$worker], $worker, 10.0)];
        $record = 'jobs@fixture';
        foreach ($case['setup'] ?? [] as $setup) {
            check("setup {$setup} is known", $setup === 'worker-maintains-jobs');
            $me->record($record)->manage(['maintainers' => [$worker]]);
        }
        $leases = [];
        foreach ($case['steps'] as $i => $step) {
            $at = "{$case['id']} step $i {$step['as']} {$step['op']} " . ($step['name'] ?? '');
            $locks = $buses[$step['as']]->record($record)->locks;
            $expect = $step['expect'] ?? [];
            $ttl = $step['ttl_s'] ?? 0;
            switch ($step['op']) {
                case 'try':
                    [$ok, $lease] = vectorStep($at, $step, fn() => $locks->tryAcquire($step['name'], $ttl));
                    if ($ok) { $leases[] = $lease; }
                    break;
                case 'acquire':
                    [$ok, $lease] = vectorStep($at, $step, fn() => $locks->acquire($step['name'], $ttl, $step['wait_s'] ?? 0));
                    if ($ok) { $leases[] = $lease; }
                    break;
                case 'extend':
                    vectorStep($at, $step, fn() => $locks->extend($step['name'], $ttl));
                    break;
                case 'release':
                    vectorStep($at, $step, fn() => $locks->release($step['name']));
                    break;
                case 'force':
                    [$ok, $got] = vectorStep($at, $step, fn() => $locks->forceRelease($step['name']));
                    if ($ok) { check("$at: displaced holder", $got === $expect['displaced'], var_export($got, true)); }
                    break;
                case 'holders':
                    [$ok, $got] = vectorStep($at, $step, fn() => $locks->holders());
                    if ($ok) {
                        check("$at: holders", array_map(fn($h) => $h['holder'], $got) === $expect['holders'], json_encode(array_map(fn($h) => $h['holder'], $got)));
                    }
                    break;
                default:
                    check("$at: known op", false, $step['op']);
            }
        }
        // The vector held these on purpose; the library only logs a lease left held, and that is not this test's noise.
        foreach ($leases as $lease) { try { $lease->release(); } catch (Throwable) {} }
        vectorFixtureStop($fixture);
    }
});

/** A daemon whose /identity answers $identity raw, whose GET /ls answers $refuse, and any other path {"you":..}; every path is logged to "$sock.paths". */
function vectorDaemon(string $sock, string $identity, ?array $refuse = null): int
{
    @unlink("$sock.paths");
    return fake($sock, function ($line) use ($sock, $identity, $refuse) {
        $path = explode(' ', $line)[1] ?? '';
        file_put_contents("$sock.paths", $path . "\n", FILE_APPEND);
        $bare = explode('?', $path)[0];
        if ($bare === '/identity') { return [0, 200, $identity]; }
        if ($refuse !== null && $bare === '/ls') {
            return [0, $refuse['status'], $refuse['body'], isset($refuse['allow']) ? "Allow: {$refuse['allow']}\r\n" : ''];
        }
        return [0, 200, '{"you":"owner@fixture"}'];
    }, 200, false);
}
function vectorPaths(string $sock): array { return array_values(array_filter(explode("\n", (string) @file_get_contents("$sock.paths")))); }

section('shared identity vectors', function () use ($dir) {
    $sock = "$dir/php-vec-identity.sock";
    foreach (vectorRows('identity') as $case) {
        $pid = vectorDaemon($sock, $case['identity']);
        $bus = Bus::connect($sock, 't');
        $e = thrown(fn() => $bus->status());
        $expect = $case['expect'];
        if (isset($expect['fatal'])) {
            check("{$case['id']}: fatal naming it", $e !== null && str_contains($e->getMessage(), $expect['fatal']), $e ? $e->getMessage() : 'no error');
            check("{$case['id']}: the daemon saw only /identity", vectorPaths($sock) === ['/identity'], json_encode(vectorPaths($sock)));
        } else {
            check("{$case['id']}: serves", $e === null, $e ? $e->getMessage() : '');
            check("{$case['id']}: /identity was first", (vectorPaths($sock)[0] ?? '') === '/identity', json_encode(vectorPaths($sock)));
        }
        unfake($pid);
    }
});

section('shared refusal vectors', function () use ($dir) {
    $sock = "$dir/php-vec-refusal.sock";
    $current = '{"protocol":1,"protocol_min":1}';
    foreach (vectorRows('refusals') as $case) {
        if (isset($case['call'])) {
            $pid = vectorDaemon($sock, $current);
            $locks = Bus::connect($sock, 't')->record('jobs@localhost')->locks;
            $c = $case['call'];
            $e = thrown(fn() => match ($c['op']) {
                'acquire' => $locks->acquire($c['name'], $c['ttl_s'], $c['wait_s']),
                'try' => $locks->tryAcquire($c['name'], $c['ttl_s']),
                'extend' => $locks->extend($c['name'], $c['ttl_s']),
            });
            check("{$case['id']}: refused by the client", $e instanceof BusException && !($e instanceof Refusal), $e ? get_class($e) : 'accepted');
            $not = $case['expect']['not_requested'];
            check("{$case['id']}: $not never reached the daemon", !in_array($not, array_map(fn($p) => explode('?', $p)[0], vectorPaths($sock)), true), json_encode(vectorPaths($sock)));
            unfake($pid);
            continue;
        }
        $pid = vectorDaemon($sock, $current, $case['daemon']);
        $bus = Bus::connect($sock, 't');
        $e = thrown(fn() => $bus->list());
        $want = $case['expect'];
        check("{$case['id']}: status, kind and message", $e instanceof Refusal
            && $e->status() === $want['status'] && ($e->kind() ?? '') === $want['kind'] && $e->getMessage() === $want['message'],
            $e ? get_class($e) . ' ' . $e->getMessage() : 'no error');
        unfake($pid);
    }
});

/** The value at a dotted path of decoded JSON: map keys and list indexes; [found, value]. */
function eventPath(mixed $value, string $path): array
{
    foreach (explode('.', $path) as $key) {
        if (!is_array($value) || !array_key_exists(ctype_digit($key) && array_is_list($value) ? (int) $key : $key, $value)) { return [false, null]; }
        $value = $value[ctype_digit($key) && array_is_list($value) ? (int) $key : $key];
    }
    return [true, $value];
}

/**
 * The shared event-log and event-subscription vectors: the daemon Owner, the agent whose log it is, a third
 * party and a source Maintainer act on a fixture daemon with its own #bus reader. A subscription copy is read
 * from the destination queue the step names; no ack or done is sent for it (it is a notice).
 */
function eventVectors(string $file): void
{
    $who = ['owner' => 'owner@fixture', 'agent' => '#caller@fixture', 'third' => '#outsider@fixture', 'worker' => '#worker@fixture'];
    foreach (vectorRows($file) as $case) {
        $fixture = vectorFixture();
        $info = $fixture[2];
        $buses = array_map(fn($name) => Bus::connect($info['addr'], $info['tokens'][$name], $name, 10.0), $who);
        $answers = [];
        $subscription = '';
        $sub = function ($v) use (&$subscription) { return is_string($v) ? str_replace('$subscription', $subscription, $v) : $v; };
        foreach ($case['steps'] as $i => $step) {
            $at = "{$case['id']} step $i {$step['op']}";
            $bus = $buses[$step['as']] ?? null;
            if ($bus === null) { check("$at: known identity", false, $step['as']); continue; }
            switch ($step['op']) {
                case 'call':
                    $body = $sub($step['body']);
                    $outcome = null;
                    $e = thrown(function () use ($bus, $body, &$outcome) { $outcome = $bus->call('#bus', $body, new CallOptions(5)); });
                    if ($e !== null || !$outcome instanceof Answer) { check("$at: answered", false, $e ? get_class($e) . ' ' . $e->getMessage() : get_class($outcome)); break; }
                    $answer = $outcome->message->body;
                    $answers[$i] = $answer;
                    $decoded = json_decode($answer, true);
                    if (str_starts_with($body, 'sub add ') && is_array($decoded) && is_string($decoded['id'] ?? null)) {
                        $subscription = $decoded['id'];
                    } elseif (str_starts_with($body, 'sub add ') && isset($step['expect']['target'])) {
                        check("$at: sub add returned an id", false, $answer);
                    }
                    foreach ($step['expect'] ?? [] as $path => $want) {
                        [$found, $got] = eventPath($decoded, $path);
                        $want = $sub($want);
                        check("$at: $path", $found && $got === $want, "got " . json_encode($got) . " want " . json_encode($want) . "; reply $answer");
                    }
                    if (isset($step['same_answer_as'])) {
                        check("$at: the reply is byte for byte step {$step['same_answer_as']}'s", $answer === ($answers[$step['same_answer_as']] ?? null), $answer);
                    }
                    break;
                case 'send':
                    $e = thrown(fn() => $bus->send('#bus', $step['body']));
                    check("$at: queued", $e === null, $e ? $e->getMessage() : '');
                    break;
                case 'manage':
                    $e = thrown(fn() => $bus->record($step['name'])->manage($step['changes']));
                    check("$at: managed", $e === null, $e ? get_class($e) . ' ' . $e->getMessage() : '');
                    break;
                case 'inbox':
                    $m = $bus->consume(new ConsumeOptions(inbox: $step['inbox'] ?? null, wait: 0.3));
                    if (($step['expect']['empty'] ?? false) === true) {
                        check("$at: the inbox is empty", $m === null, $m ? "{$m->from}: {$m->body}" : '');
                        break;
                    }
                    if ($m === null) { check("$at: a copy was waiting", false, 'the inbox was empty'); break; }
                    $seen = ['from' => $m->from, 'to' => $m->to, 'topic' => $m->topic ?? '', 'tag' => $m->tag ?? '',
                        'receipt' => $m->receipt ?? '', 're' => $m->re ?? '',
                        'wait' => $m->deadline !== null ? 'set' : '',   // this client reads a waiting call as a message with a deadline
                        'body' => json_decode($m->body, true)];
                    foreach ($step['expect'] as $path => $want) {
                        [$found, $got] = eventPath($seen, $path);
                        check("$at: copy $path", $found && $got === $want, 'got ' . json_encode($got) . ' want ' . json_encode($want));
                    }
                    break;
                default:
                    check("$at: known op", false, $step['op']);
            }
        }
        vectorFixtureStop($fixture);
    }
}
section('shared event-log vectors', fn() => eventVectors('events'));
section('shared event-subscription vectors', fn() => eventVectors('event-subscriptions'));

section('event-log example', function () {
    $fixture = vectorFixture();
    $lines = eventLogExample($fixture[2]);
    check('the event-log example prints what it documents', $lines === [
        'written: alert disk full',
        'owner reads: 1 alert, newest disk full',
        'owner lists: #caller@fixture',
        'a third party: forbidden',
        'the writer reading its own log: forbidden',
    ], json_encode($lines));
    vectorFixtureStop($fixture);
});
section('event-subscription example', function () {
    $fixture = vectorFixture();
    $lines = eventSubscriptionExample($fixture[2]);
    check('the event-subscription example prints what it documents', $lines === [
        'listed: 1 subscription',
        'delivered: 1 copy',
        'copy from #bus: alert disk full',
        'one copy only: true',
        'after cancelling, matched: 0',
    ], json_encode($lines));
    vectorFixtureStop($fixture);
});
