<?php
// J43: a PHP reader that gives up on its poll and polls again, over https to a
// daemon that offers HTTP/2, with two messages sent between. run.php starts it
// with curl.cainfo naming the test certificate and reads the counts it prints.
// Env: AB_TEST_HTTPS, AB_TEST_ADDR (the socket, for the sender and the
// watcher), AB_TEST_OWNER, AB_TEST_OWNER_TOKEN, AB_REPLACED_READER and its
// token AB_REPLACED_TOKEN, AB_REPLACED_RUNS. AB_REPLACED_STATUS_ADDR lets the
// unreadable-count probe point only the watcher's lookups at a missing socket.
declare(strict_types=1);

require __DIR__ . '/runtime.php';
require __DIR__ . '/../src/autoload.php';

use AgentBus\{Bus, Http, UncertainOutcome};

/** Waiting reads on this inbox, asked over $socket as the owner; -1 when unreadable. */
function waiting(string $socket, string $reader): int
{
    $c = curl_init('http://localhost/lookup?' . http_build_query(['name' => $reader]));
    curl_setopt_array($c, [CURLOPT_UNIX_SOCKET_PATH => $socket, CURLOPT_RETURNTRANSFER => true,
        CURLOPT_HTTPHEADER => ['X-Agent-Bus-Token: ' . getenv('AB_TEST_OWNER_TOKEN')], CURLOPT_TIMEOUT => 5]);
    $s = json_decode((string) curl_exec($c), true);
    return is_array($s) && is_int($s['readers'] ?? null) ? $s['readers'] : -1;
}

$reader = getenv('AB_REPLACED_READER');
// Arm the watcher before curl starts. Observe only the fixture's inbox, so
// unrelated daemon readers cannot hide or stand in for this poll.
if (($argv[1] ?? '') === 'watch') {
    $status = getenv('AB_REPLACED_STATUS_ADDR') ?: getenv('AB_TEST_ADDR');
    while (fgets(STDIN) !== false) {
        $now = waiting($status, $reader);
        if ($now !== 0) {
            echo $now < 0 ? "unreadable\n" : "inbox already has a reader\n";
            fflush(STDOUT);
            continue;
        }
        echo "ready\n";
        fflush(STDOUT);
        $until = hrtime(true) + 5_000_000_000;
        do {
            $now = waiting($status, $reader);
            if ($now !== 0) { break; }
            usleep(1000);
        } while (hrtime(true) < $until);
        echo match (true) {
            $now < 0 => "unreadable\n",
            $now === 1 => "seen\n",
            $now > 1 => "inbox has more than one reader\n",
            default => "missed\n",
        };
        fflush(STDOUT);
    }
    exit(0);
}

$runs = (int) getenv('AB_REPLACED_RUNS');
$http = new Http(getenv('AB_TEST_HTTPS'), getenv('AB_REPLACED_TOKEN'), 10.0);
$sender = Bus::connect(getenv('AB_TEST_ADDR'), getenv('AB_TEST_OWNER_TOKEN'), getenv('AB_TEST_OWNER'), 10.0);
$watcher = proc_open(testPhp([__FILE__, 'watch']), [0 => ['pipe', 'r'], 1 => ['pipe', 'w']], $pipes);

$http->json('GET', '/identity');
$other = $http->version();
$polls = [];
$lost = 0; $doubled = 0; $abandoned = 0; $admitted = 0; $errors = [];
for ($run = 0; $run < $runs; $run++) {
    // Retry an unobserved setup attempt with a longer curl deadline. It has
    // sent no messages and counts for nothing. Only a seen, timed-out poll
    // qualifies for the replacement check.
    foreach ([0.3, 0.6, 1.2] as $timeout) {
        fwrite($pipes[0], "watch\n");
        $ready = trim((string) fgets($pipes[1]));
        if ($ready !== 'ready') {
            $errors[] = "run $run: the watcher could not arm ($ready)";
            break 2;
        }
        try {
            $http->json('GET', '/consume', ['wait' => '30s'], null, true, $timeout);
            $errors[] = "run $run: the 30 s poll answered within $timeout seconds";
            break 2;
        } catch (UncertainOutcome $e) {
            if ($e->getCode() !== 28) { $errors[] = "run $run: " . $e->getMessage(); break 2; }
        }
        $observation = trim((string) fgets($pipes[1]));
        if ($observation === 'seen') { break; }
        if ($observation !== 'missed') {
            $errors[] = "run $run: the watcher could not observe the old poll ($observation)";
            break 2;
        }
    }
    if ($observation !== 'seen') { $errors[] = "run $run: the old poll was never waiting"; break; }
    $abandoned++;
    $admitted++;
    $sender->send($reader, 'one');
    $sender->send($reader, 'two');
    // Its replacement reads both.
    $got = [];
    for ($i = 0; $i < 2; $i++) {
        $e = $http->json('GET', '/consume', ['wait' => '2s'], null, true, 4.0);
        $polls[$http->version()] = true;
        if (is_array($e)) { $got[$e['body']] = ($got[$e['body']] ?? 0) + 1; }
    }
    // A second copy would still be queued: one more read, without waiting.
    $e = $http->json('GET', '/consume', ['wait' => '0s'], null, true, 4.0);
    if (is_array($e)) { $got[$e['body']] = ($got[$e['body']] ?? 0) + 1; }
    if (($got['one'] ?? 0) === 0 || ($got['two'] ?? 0) === 0) { $lost++; }
    if (($got['one'] ?? 0) > 1 || ($got['two'] ?? 0) > 1) { $doubled++; }
}
fclose($pipes[0]); proc_close($watcher);
echo json_encode(['runs' => $runs, 'abandoned' => $abandoned, 'admitted' => $admitted, 'lost' => $lost,
    'doubled' => $doubled, 'other' => $other, 'polls' => array_keys($polls), 'errors' => $errors]), "\n";
