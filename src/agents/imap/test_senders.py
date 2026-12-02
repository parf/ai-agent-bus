"""A subscription's from= sender allow-list (Plans/R1.0-Release/imap-folders.md#sender-allow-list-t-60)."""
import unittest

from test_imap import proxy
import test_forwarding as base
from forwarding import REJECTED
import senders


def mail(*headers, subject='invoice'):
    return ('\r\n'.join(headers) + '\r\nSubject: ' + subject + '\r\n\r\nexternal mail').encode()


class PatternTests(unittest.TestCase):
    def test_patterns_are_folded_to_lower_case_and_idna_a_labels(self):
        self.assertEqual(senders.token('Ann@Example.TEST,*@Bücher.Example,ann@example.test'),
                         ['ann@example.test', '*@xn--bcher-kva.example'])
        self.assertEqual(senders.patterns(['*@XN--BCHER-KVA.example']), ['*@xn--bcher-kva.example'])

    def test_a_bad_pattern_or_list_is_refused_naming_the_rule(self):
        for value in ('example.test', '@example.test', 'ann@', '*.example.test', 'ann@*.example.test',
                      '*@*', 'a*@example.test', 'ann@exa mple.test', 'ann@-x.test', 'ann@x..test',
                      '/ann/', 'ann@example.test,', ',ann@example.test', 'ann@example.test, bob@example.test',
                      ','.join(f'u{n}@example.test' for n in range(21))):
            with self.subTest(value=value), self.assertRaisesRegex(senders.SenderError, 'user@domain or \\*@domain'):
                senders.token(value)
        self.assertEqual(len(senders.token(','.join(f'u{n}@example.test' for n in range(20)))), 20)

    def test_an_empty_list_is_refused_never_read_as_allow_none_or_anyone(self):
        for value in ('', ' ', '\t'):
            with self.subTest(value=value), self.assertRaisesRegex(senders.SenderError, 'at least one sender'):
                senders.token(value)
        with self.assertRaisesRegex(senders.SenderError, 'at least one sender'):
            senders.patterns([])

    def test_a_whole_domain_matches_none_of_its_subdomains(self):
        allowed = senders.token('*@corp.test,ann@example.test')
        for address, expected in (('x@corp.test', True), ('x@mail.corp.test', False), ('x@corp.test.evil', False),
                                  ('ann@example.test', True), ('bob@example.test', False), ('ann@sub.example.test', False),
                                  ('ANN@EXAMPLE.test', True), ('X@Corp.Test', True)):
            with self.subTest(address=address):
                self.assertIs(senders.matches(allowed, address), expected)


class ParseTests(unittest.TestCase):
    def test_from_comes_before_the_filter_and_folder_in_text_and_as_a_list_in_json(self):
        self.assertEqual(proxy.parse('sub add #target@t from=Ann@Example.test,*@corp.test /^a  b$/i --folder "Other Box"'),
                         {'method': 'sub.add', 'target': '#target@t', 'filter': '/^a  b$/i', 'folder': 'Other Box',
                          'from': ['ann@example.test', '*@corp.test']})
        self.assertEqual(proxy.parse('{"method":"sub.add","target":"#target@t","from":["ann@example.test"]}'),
                         proxy.parse('sub add #target@t from=ann@example.test'))
        self.assertNotIn('from', proxy.parse('sub add #target@t /from=ann@example.test/'))

    def test_an_empty_or_bad_from_refuses_the_add(self):
        for body in ('sub add #target@t from=', 'sub add #target@t from= /invoice/', 'sub add #target@t from=  ',
                     '{"method":"sub.add","target":"#target@t","from":[]}'):
            with self.subTest(body=body), self.assertRaisesRegex(ValueError, 'at least one sender'):
                proxy.parse(body)
        for body in ('sub add #target@t from=example.test', 'sub add #target@t from=*@*.example.test',
                     '{"method":"sub.add","target":"#target@t","from":"ann@example.test"}',
                     '{"method":"sub.add","target":"#target@t","from":["ann@example.test", 7]}'):
            with self.subTest(body=body), self.assertRaisesRegex(ValueError, 'user@domain or'):
                proxy.parse(body)


class SenderForwardingTests(unittest.TestCase):
    setUp = base.ForwardingTests.setUp
    message = base.ForwardingTests.message
    start = base.ForwardingTests.start
    row = base.ForwardingTests.row

    def add(self, allowed, pattern=''):
        return self.worker.add(self.author, '#target@t', pattern, senders=senders.token(allowed))

    def arrive(self, *headers, subject='invoice'):
        uid = self.source.uidnext
        self.source.messages[uid] = mail(*headers, subject=subject)
        self.source.uidnext = uid + 1
        return uid

    def run_once(self):
        self.clock.advance(60)
        self.worker.tick()

    def counts(self, sub):
        row = self.row(sub)
        return row['sent'], row['dropped'], self.bus.kv.data.get(REJECTED, {}).get(sub['id'], 0)

    def test_an_exact_sender_and_a_whole_domain_forward_and_others_are_rejected_not_dropped(self):
        sub = self.add('ann@example.test,*@corp.test')
        self.assertEqual(self.row(sub)['selector']['from'], ['ann@example.test', '*@corp.test'])
        self.arrive('From: Ann <ann@example.test>')
        self.arrive('From: x@corp.test')
        self.arrive('From: bob@example.test')
        self.arrive('From: x@mail.corp.test')
        self.run_once()
        self.assertEqual(len(self.bus.sent), 2)
        self.assertEqual(self.counts(sub), (2, 0, 2))
        self.assertEqual(self.worker.warnings, {})
        self.assertEqual(self.source.bodies, [100, 101])   # a rejected mail's body is never fetched
        listed = self.worker.text(self.author)
        self.assertIn('from=ann@example.test,*@corp.test from_uid=100 sent=2 dropped=0 rejected=2', listed)

    def test_a_subdomain_is_not_its_parent_domain(self):
        sub = self.add('*@corp.test')
        self.arrive('From: x@mail.corp.test')
        self.run_once()
        self.assertEqual(self.bus.sent, [])
        self.assertEqual(self.counts(sub), (0, 0, 1))

    def test_case_is_folded_on_both_sides(self):
        sub = self.add('Ann@Example.TEST')
        self.assertEqual(self.row(sub)['selector']['from'], ['ann@example.test'])
        self.arrive('From: ANN@EXAMPLE.test')
        self.run_once()
        self.assertEqual(self.counts(sub), (1, 0, 0))

    def test_an_idn_domain_matches_as_a_labels_either_way_it_is_written(self):
        sub = self.add('*@bücher.example')
        self.assertEqual(self.row(sub)['selector']['from'], ['*@xn--bcher-kva.example'])
        self.arrive('From: a@xn--bcher-kva.example')
        self.arrive('From: b@XN--BCHER-KVA.example')
        self.arrive('From: c@xn--bcher-kva.example.other')
        self.run_once()
        self.assertEqual(self.counts(sub), (2, 0, 1))

    def test_only_the_from_header_is_matched_never_sender(self):
        sub = self.add('ann@example.test')
        self.arrive('From: other@elsewhere.test', 'Sender: ann@example.test')
        self.arrive('From: ann@example.test', 'Sender: other@elsewhere.test')
        self.run_once()
        self.assertEqual(len(self.bus.sent), 1)
        self.assertIn('From: ann@example.test', self.bus.sent[0][1])
        self.assertEqual(self.counts(sub), (1, 0, 1))

    def test_a_from_with_several_addresses_or_none_is_never_forwarded(self):
        sub = self.add('ann@example.test')
        self.arrive('From: ann@example.test, bob@example.test')
        self.arrive('From: ann@example.test', 'From: ann@example.test')
        self.arrive('From: undisclosed-recipients:;')
        self.arrive('Sender: ann@example.test')
        self.run_once()
        self.assertEqual(self.bus.sent, [])
        self.assertEqual(self.counts(sub), (0, 0, 0))
        self.assertEqual(self.worker.warnings, {'invalid_text': 4})

    def test_the_filter_and_from_must_both_pass(self):
        sub = self.add('ann@example.test', '/invoice/')
        self.arrive('From: ann@example.test', subject='hello')       # from= passes, the filter does not
        self.arrive('From: bob@example.test', subject='invoice')     # the filter passes, from= does not
        self.arrive('From: ann@example.test', subject='invoice 7')   # both pass
        self.run_once()
        self.assertEqual(len(self.bus.sent), 1)
        self.assertIn('invoice 7', self.bus.sent[0][1])
        self.assertEqual(self.counts(sub), (1, 0, 1))   # rejected counts only mail the filter passed

    def test_a_subscription_without_from_is_unchanged_beside_one_with_it(self):
        plain = self.worker.add(self.author, '#plain@t', '')
        listed = self.add('ann@example.test')
        self.assertEqual(self.row(plain)['selector'], {'validity': 7, 'from_uid': 100})
        self.arrive('From: bob@example.test')
        self.run_once()
        self.assertEqual([target for target, _, _ in self.bus.sent], ['#plain@t'])
        self.assertEqual(self.bus.kv.data[REJECTED], {listed['id']: 1})
        text = self.worker.text(self.author)
        self.assertIn(f"{plain['id']} #plain@t by=#author@t", text)
        self.assertNotIn('rejected', [line for line in text.splitlines() if line.startswith(plain['id'])][0])

    def test_deleting_a_subscription_forgets_its_rejected_count(self):
        keep, gone = self.add('ann@example.test'), self.add('ann@example.test')
        self.arrive('From: bob@example.test')
        self.run_once()
        self.assertEqual(self.bus.kv.data[REJECTED], {keep['id']: 1, gone['id']: 1})
        self.worker.delete(self.author, gone['id'])
        self.assertEqual(self.bus.kv.data[REJECTED], {keep['id']: 1})

    def test_a_stored_from_list_not_in_its_folded_form_is_refused(self):
        sub = self.add('ann@example.test')
        self.bus.kv.data['sub.' + sub['id']]['selector']['from'] = ['Ann@example.test']
        self.assertIn('invalid subscription state', self.worker.text(self.message('#boss@t', ['owner'])))


if __name__ == '__main__': unittest.main()
