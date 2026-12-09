import copy
import random
import unittest

from batch_job import DONE, FAILED, INTERRUPTED, RUNNING, UNKNOWN, Jobs, Refused, custom_id, index_of, ordered


class FakeKV:
    """An agent record's KV: JSON values by name, copied in and out as the daemon would."""

    def __init__(self):
        self.values = {}

    def set(self, key, value, *, kind="string"):
        assert kind == "json"
        self.values[key] = copy.deepcopy(value)

    def get(self, key, *, kind="string"):
        if key not in self.values:
            raise KeyError(key)
        value = copy.deepcopy(self.values[key])
        meanwhile, self.meanwhile = getattr(self, "meanwhile", None), None
        if meanwhile:
            meanwhile()  # another process writes right after this read
        return value

    def list(self):
        return {"json": [{"name": name} for name in self.values]}

    def json(self, key, *operations):
        for operation in operations:
            assert operation["op"] == "set"
            self.values.setdefault(key, {})[operation["key"]] = copy.deepcopy(operation["value"])


def jobs():
    logged = []
    return Jobs(FakeKV(), logged.append), logged


class Order(unittest.TestCase):
    def test_results_out_of_order_come_back_in_the_callers_order(self):
        results = [{"id": custom_id(i), "answer": f"answer {i}"} for i in range(50)]
        random.Random(7).shuffle(results)
        items = ordered(50, results)
        self.assertEqual([i["answer"] for i in items], [f"answer {i}" for i in range(50)])

    def test_unknown_repeated_and_missing_ids(self):
        items = ordered(3, [{"id": "item-2", "answer": "b"}, {"id": "item-2", "answer": "again"},
                            {"id": "item-9", "answer": "foreign"}, {"id": "item-01", "answer": "padded"},
                            {"id": "item-0", "error": "too long " * 100}])
        self.assertEqual([i["outcome"] for i in items], ["failed", "dropped", "done"])
        self.assertEqual(items[2]["answer"], "b")
        self.assertLessEqual(len(items[0]["error"]), 300)

    def test_index_of(self):
        self.assertEqual(index_of("item-0", 1), 0)
        for bad in ("item-1", "item--1", "x-0", None, 3, "item-0 "):
            self.assertIsNone(index_of(bad, 1))


class Lifecycle(unittest.TestCase):
    def test_updates_carry_the_whole_state_with_an_increasing_seq_and_only_on_change(self):
        store, _ = jobs()
        job = store.create("#alice@n", {"topic": "t"}, "m", 4)
        first = store.submitted(job, "batch_1", "validating")
        self.assertEqual((first["seq"], first["state"], first["waiting"]), (1, RUNNING, 4))
        self.assertIsNone(store.observe(job, "validating", {}))
        second = store.observe(job, "in_progress", {"completed": 1, "failed": 1})
        self.assertEqual((second["seq"], second["done"], second["failed"], second["waiting"]), (2, 1, 1, 2))
        self.assertIsNone(store.observe(job, "in_progress", {"completed": 1, "failed": 1}))
        self.assertEqual(store.read(job["job"], "#alice@n")["seq"], 2)

    def test_only_the_caller_reads_a_job_and_a_stranger_cannot_tell_it_exists(self):
        store, _ = jobs()
        job = store.create("#alice@n", {}, "m", 1)
        self.assertEqual(store.read(job["job"], "#alice@n")["job"], job["job"])
        with self.assertRaises(Refused) as other:
            store.read(job["job"], "#bob@n")
        with self.assertRaises(Refused) as missing:
            store.read("batch-0000000000000000", "#bob@n")
        self.assertEqual(str(other.exception).replace(job["job"], "J"), str(missing.exception).replace("batch-0000000000000000", "J"))

    def test_expiry_keeps_done_items_and_drops_the_rest_with_one_error_naming_each(self):
        store, logged = jobs()
        job = store.create("#alice@n", {}, "m", 4)
        store.submitted(job, "batch_1", "validating")
        final, items = store.finish(job, "expired", [{"id": "item-2", "answer": "two"}, {"id": "item-0", "error": "bad"}])
        self.assertEqual([i["outcome"] for i in items], ["failed", "dropped", "done", "dropped"])
        self.assertEqual((final["state"], final["dropped"], final["done"], final["failed"]), (DONE, ["item-1", "item-3"], 1, 1))
        self.assertEqual(final["failed_items"], {"item-0": "bad"})
        self.assertEqual(logged, ["batch %s: provider batch batch_1 ended expired; dropped unfinished items: item-1, item-3" % job["job"]])

    def test_a_cancel_by_the_provider_is_handled_as_expiry(self):
        store, logged = jobs()
        job = store.create("#a@n", {}, "m", 2)
        store.submitted(job, "b", "in_progress")
        final, _ = store.finish(job, "cancelled", [])
        self.assertEqual(final["dropped"], ["item-0", "item-1"])
        self.assertIn("ended cancelled", logged[0])

    def test_a_failed_batch_fails_the_job_with_the_providers_reason(self):
        store, _ = jobs()
        job = store.create("#a@n", {}, "m", 2)
        store.submitted(job, "b", "validating")
        final, items = store.finish(job, "failed", [], "Batch request 'item-1' contains unsupported content.")
        self.assertEqual((final["state"], items), (FAILED, []))
        self.assertIn("unsupported", final["error"])

    def test_an_unrecorded_submit_found_after_a_restart_is_unknown_and_never_resent(self):
        store, logged = jobs()
        pending = store.create("#a@n", {}, "m", 1)
        again = Jobs(store.kv, logged.append)
        again.unknown(again.load(pending["job"]), "restarted")
        self.assertEqual(again.read(pending["job"], "#a@n")["state"], UNKNOWN)
        self.assertIn("not sent again", logged[-1])

    def test_a_vanished_provider_batch_interrupts_the_job(self):
        store, _ = jobs()
        job = store.create("#a@n", {}, "m", 1)
        store.submitted(job, "b", "in_progress")
        self.assertEqual(store.interrupted(job, "410 Gone")["state"], INTERRUPTED)
        self.assertEqual(store.load(job["job"])["state"], INTERRUPTED)

    def test_a_late_ack_changes_only_acked(self):
        store, _ = jobs()
        job = store.create("#a@n", {}, "m", 1)
        stale = Jobs(store.kv, lambda _: None)  # the answering process, slow to ack
        store.submitted(job, "b", "in_progress")
        # A poller holding the lease finishes the job while the ack is under way (right after any read it makes).
        store.kv.meanwhile = lambda: store.finish(job, "completed", [{"id": "item-0", "answer": "x"}], result_file="r.json")
        stale.ack(job["job"])
        if store.kv.meanwhile:
            store.kv.meanwhile()
            store.kv.meanwhile = None
        saved = store.load(job["job"])
        self.assertEqual((saved["state"], saved["seq"], saved.get("result")), (DONE, 2, "r.json"), "the later state survives the ack")


if __name__ == "__main__":
    unittest.main()
