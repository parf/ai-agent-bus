import contextlib
import http.client
import io
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

import linear
import queries

KEY = 'lin_api_fixture_secret_do_not_echo'
TEAM = '11111111-1111-4111-8111-111111111111'
OTHER = '22222222-2222-4222-8222-222222222222'
STATE = '33333333-3333-4333-8333-333333333333'
ISSUE_ID = '44444444-4444-4444-8444-444444444444'
COMMENT_ID = '55555555-5555-4555-8555-555555555555'
USER = '66666666-6666-4666-8666-666666666666'
LABEL = '77777777-7777-4777-8777-777777777777'
NEW_LABEL = 'bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb'
SECOND_ID = '88888888-8888-4888-8888-888888888888'
SECOND = 'EXAMPLE-124'
ROOT_ID = '99999999-9999-4999-8999-999999999999'
LINK_ID = 'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa'
WORKSPACE = 'example-workspace'
ISSUE = 'EXAMPLE-123'
URL = f'https://linear.app/{WORKSPACE}/issue/{ISSUE}'


def page(items, cursor=None):
    return {'nodes': items, 'pageInfo': {'hasNextPage': cursor is not None, 'endCursor': cursor}}


def detail(**override):
    return {'id': ISSUE_ID, 'identifier': ISSUE, 'title': 'Example issue',
            'description': '# Markdown\n\nA **detail**.', 'createdAt': '2026-01-01T00:00:00.000Z',
            'updatedAt': '2026-02-01T00:00:00.000Z', 'completedAt': None,
            'state': {'id': STATE, 'name': 'Example open', 'type': 'started'},
            'team': {'id': TEAM, 'key': 'EXAMPLE', 'name': 'Example team'},
            'project': None, 'assignee': {'id': USER, 'name': 'Example user'},
            'priority': 0, 'parent': None, 'relations': page([]), 'inverseRelations': page([]),
            'attachments': page([]),
            'labels': page([{'id': LABEL, 'name': 'Example'}]),
            'comments': page([{'id': COMMENT_ID, 'parentId': None, 'body': '**Comment**', 'createdAt': '2026-03-01T00:00:00.000Z',
                               'updatedAt': '2026-03-01T00:00:00.000Z', 'user': {'id': USER, 'name': 'Example user'}}],
                             'comments-cursor'),
            **override}


class HTTPReply:
    def __init__(self, data, status=200, headers=None):
        self.status = status
        self.body = data if isinstance(data, bytes) else json.dumps(data).encode()
        self.headers = headers or {}

    def getheader(self, name):
        return self.headers.get(name)

    def read(self, count):
        return self.body[:count]


class GraphQLFixture:
    def __init__(self):
        self.seen = []
        self.routes = {}
        self.closed = 0
        self.unreachable = set()

    def request(self, method, path, data, headers):
        request = json.loads(data)
        document = request['query']
        kind, name = document.strip().split()[:2]
        name = name.split('(')[0]
        self.seen.append((kind, name, path, headers, request))
        assert method == 'POST'
        handler = self.routes[name]
        self.response = handler(request['variables']) if callable(handler) else handler

    def getresponse(self):
        if isinstance(self.response, BaseException):
            raise self.response
        return self.response

    def close(self):
        self.closed += 1

    def open(self, origin, timeout):
        assert origin.geturl() == 'https://api.linear.app'
        assert timeout > 0
        self.opened = getattr(self, 'opened', 0) + 1
        return self

    def connect(self):
        # The workspace check is each call's first connection; a later one is the operation's.
        if self.opened in self.unreachable:
            raise OSError('no route to ' + KEY)

    def data(self, operation, field, value):
        self.routes[operation] = HTTPReply({'data': {field: value}})

    def requests(self, operation):
        return [request for _, name, _, _, request in self.seen if name == operation]

    def operations(self):
        return [name for _, name, *_ in self.seen]

    def mutations(self):
        return [name for kind, name, *_ in self.seen if kind == 'mutation']


class LinearAgent(unittest.TestCase):
    def setUp(self):
        self.fixture = GraphQLFixture()
        self.fixture.data('LinearWorkspace', 'organization', {'urlKey': WORKSPACE})
        self.fixture.data('LinearGet', 'issue', detail())
        self.config = {'workspace': WORKSPACE}
        patcher = patch.object(linear, 'connect', self.fixture.open)
        patcher.start()
        self.addCleanup(patcher.stop)

    def call(self, body, *, config=None, roles=(), key=KEY, status=False):
        envelope = {'body': body if isinstance(body, str) else json.dumps(body)}
        out = linear.answer(envelope, self.config if config is None else config, key, set(roles), status=status)
        return json.loads(out)

    def mutation_responses(self, *, team=TEAM):
        self.fixture.data('LinearIssueTeam', 'issue', {'id': ISSUE_ID, 'identifier': ISSUE, 'team': {'id': team}})
        self.fixture.data('LinearCreate', 'issueCreate', {'success': True, 'issue': {'identifier': ISSUE}})
        returned = {'identifier': ISSUE, 'team': {'id': team}}
        self.fixture.data('LinearUpdate', 'issueUpdate', {'success': True, 'issue': returned})
        self.fixture.data('LinearComment', 'commentCreate',
                          {'success': True, 'comment': {'id': COMMENT_ID, 'issue': returned}})

    def write(self, method, **args):
        config = {**self.config, 'write_teams': [TEAM], 'default_team': TEAM}
        return self.call({'method': method, **args}, config=config, roles=['write'])

    def linked_issues(self, *, other_team=TEAM, parent=None):
        self.mutation_responses()
        source = {'id': ISSUE_ID, 'identifier': ISSUE, 'team': {'id': TEAM}, 'parent': parent}
        target = {'id': SECOND_ID, 'identifier': SECOND, 'team': {'id': other_team}}

        def lookup(variables):
            issue = {ISSUE: source, ISSUE_ID: source, SECOND: target, SECOND_ID: target}[variables['id']]
            return HTTPReply({'data': {'issue': issue}})

        self.fixture.routes['LinearIssueTeam'] = lookup
        self.fixture.data('LinearTopLevel', 'issues', {'nodes': [{'id': ISSUE_ID}]})
        self.fixture.data('LinearRelate', 'issueRelationCreate', {'success': True, 'issueRelation': {
            'id': LINK_ID, 'issue': source, 'relatedIssue': target}})
        self.fixture.data('LinearAttach', 'attachmentCreate', {'success': True, 'attachment': {
            'id': LINK_ID, 'issue': source}})

    def comment_target(self, *, author=USER, issue_id=ISSUE_ID, team=TEAM, root=None):
        self.mutation_responses()
        issue = {'id': issue_id, 'identifier': ISSUE, 'team': {'id': team}}
        comment = {'id': COMMENT_ID, 'issue': issue, 'parentId': root, 'user': {'id': author} if author else None}
        self.fixture.routes['LinearCommentTarget'] = HTTPReply({'data': {'viewer': {'id': USER}, 'comment': comment}})
        self.fixture.data('LinearEditComment', 'commentUpdate', {'success': True, 'comment': comment})

    def test_update_changes_labels_without_replacing_the_list(self):
        self.mutation_responses()
        issue = self.call('get ' + ISSUE)
        self.fixture.data('LinearIssueTeam', 'issue', detail())
        result = self.write('update', id=ISSUE, if_updated_at=issue['updatedAt'], add_labels=[NEW_LABEL],
                            remove_labels=[issue['labels'][0]['id']], priority=2)
        self.assertEqual(result.get('identifier'), ISSUE)
        self.assertEqual(self.fixture.mutations(), ['LinearUpdate'])
        self.assertIn('updatedAt', self.fixture.requests('LinearIssueTeam')[0]['query'])
        self.assertEqual(self.fixture.requests('LinearUpdate')[0]['variables'], {
            'id': ISSUE_ID, 'input': {'addedLabelIds': [NEW_LABEL], 'removedLabelIds': [LABEL], 'priority': 2}})

    def test_changed_issue_refuses_update_before_mutation(self):
        self.mutation_responses()
        read = self.call('get ' + ISSUE)
        self.fixture.data('LinearIssueTeam', 'issue', detail(updatedAt='2026-02-01T00:00:00.001Z'))
        refused = self.write('update', id=ISSUE, if_updated_at=read['updatedAt'], title='New title')
        self.assertEqual(self.fixture.mutations(), [])
        self.assertEqual(refused.get('error'), 'issue_changed')

    def test_update_accepts_each_label_change_or_full_replacement(self):
        self.mutation_responses()
        for field, target, labels in [('add_labels', 'addedLabelIds', [NEW_LABEL]),
                                      ('remove_labels', 'removedLabelIds', [LABEL]), ('labels', 'labelIds', [])]:
            result = self.write('update', id=ISSUE, **{field: labels})
            self.assertEqual(result.get('identifier'), ISSUE)
            self.assertEqual(self.fixture.requests('LinearUpdate')[-1]['variables']['input'], {target: labels})

    def test_update_refuses_conflicting_labels_or_condition_without_edit(self):
        for fields in [dict(labels=[], add_labels=[LABEL]), dict(labels=[LABEL], remove_labels=[LABEL]),
                       dict(add_labels=[LABEL], remove_labels=[LABEL]), dict(if_updated_at=detail()['updatedAt']),
                       dict(if_updated_at=None, title='Title')]:
            self.assertEqual(self.write('update', id=ISSUE, **fields).get('error'), 'invalid_request')
        self.assertEqual(self.fixture.seen, [])

    def test_priority_and_parent_use_resolved_ids_and_explicit_clears(self):
        self.linked_issues()
        created = self.write('create', title='Child', priority=4, parent=SECOND)
        self.assertEqual(created.get('identifier'), ISSUE)
        self.assertEqual(self.fixture.requests('LinearCreate')[0]['variables']['input'],
                         {'title': 'Child', 'teamId': TEAM, 'priority': 4, 'parentId': SECOND_ID})
        self.assertEqual(self.write('update', id=ISSUE, priority=1, parent=SECOND)['identifier'], ISSUE)
        self.assertEqual(self.fixture.requests('LinearTopLevel')[0]['variables'], {'id': ISSUE_ID})
        self.linked_issues(parent={'team': {'id': TEAM}})
        self.assertEqual(self.write('update', id=ISSUE, priority=0, parent=None)['identifier'], ISSUE)
        self.assertEqual([r['variables'] for r in self.fixture.requests('LinearUpdate')], [
            {'id': ISSUE_ID, 'input': {'priority': 1, 'parentId': SECOND_ID}},
            {'id': ISSUE_ID, 'input': {'priority': 0, 'parentId': None}}])
        self.assertEqual(self.fixture.mutations(), ['LinearCreate', 'LinearUpdate', 'LinearUpdate'])

    def test_parent_changes_and_relations_require_every_team(self):
        self.linked_issues(other_team=OTHER)
        for method, args in [('create', dict(title='Child', parent=SECOND)),
                             ('update', dict(id=ISSUE, parent=SECOND)),
                             ('relate', dict(id=ISSUE, type='duplicate', related=SECOND))]:
            self.assertEqual(self.write(method, **args).get('error'), 'write_team_forbidden', method)
        self.linked_issues(parent={'team': {'id': OTHER}})
        for parent in (None, SECOND):
            self.assertEqual(self.write('update', id=ISSUE, parent=parent).get('error'), 'write_team_forbidden')
        self.linked_issues()
        self.fixture.data('LinearTopLevel', 'issues', {'nodes': []})
        self.assertEqual(self.write('update', id=ISSUE, parent=None).get('error'), 'write_team_forbidden')
        self.assertEqual(self.fixture.mutations(), [])

    def test_reply_uses_thread_root_and_edit_uses_the_comment_id(self):
        for root in (None, ROOT_ID):
            self.comment_target(root=root)
            self.assertEqual(self.write('comment', id=ISSUE, parent=COMMENT_ID, body='Reply')['comment_id'], COMMENT_ID)
            self.assertEqual(self.fixture.requests('LinearComment')[-1]['variables'],
                             {'input': {'issueId': ISSUE_ID, 'parentId': root or COMMENT_ID, 'body': 'Reply'}})
        self.assertEqual(self.write('edit_comment', comment_id=COMMENT_ID, body='Edited'),
                         {'identifier': ISSUE, 'url': URL, 'comment_id': COMMENT_ID})
        self.assertEqual(self.fixture.requests('LinearEditComment')[0]['variables'],
                         {'id': COMMENT_ID, 'input': {'body': 'Edited'}})
        self.assertEqual(self.fixture.mutations(), ['LinearComment', 'LinearComment', 'LinearEditComment'])

    def test_comment_author_and_actual_issue_before_mutation(self):
        for author in (None, OTHER):
            self.comment_target(author=author)
            self.assertEqual(self.write('edit_comment', comment_id=COMMENT_ID, body='Edit').get('error'),
                             'comment_author_required')
        self.comment_target(team=OTHER)
        self.assertEqual(self.write('edit_comment', comment_id=COMMENT_ID, body='Edit').get('error'),
                         'write_team_forbidden')
        self.assertEqual(self.write('edit_comment', id=ISSUE, comment_id=COMMENT_ID, body='Edit').get('error'),
                         'invalid_request')
        self.comment_target(issue_id=SECOND_ID)
        self.assertEqual(self.write('comment', id=ISSUE, parent=COMMENT_ID, body='Reply').get('error'),
                         'invalid_request')
        self.assertEqual(self.fixture.mutations(), [])

    def test_relation_direction_and_attachment_fields(self):
        self.linked_issues()
        for kind in ('related', 'blocks', 'duplicate'):
            self.assertEqual(self.write('relate', id=ISSUE, type=kind, related=SECOND),
                             {'identifier': ISSUE, 'url': URL, 'relation_id': LINK_ID})
            self.assertEqual(self.fixture.requests('LinearRelate')[-1]['variables'],
                             {'input': {'type': kind, 'issueId': ISSUE_ID, 'relatedIssueId': SECOND_ID}})
        link = {'title': 'Report', 'url': 'https://example.org/result'}
        self.assertEqual(self.write('attach', id=ISSUE, **link),
                         {'identifier': ISSUE, 'url': URL, 'attachment_id': LINK_ID})
        self.assertEqual(self.fixture.requests('LinearAttach')[0]['variables'], {'input': {'issueId': ISSUE_ID, **link}})
        self.assertEqual(self.fixture.mutations(), ['LinearRelate'] * 3 + ['LinearAttach'])

    def test_get_shows_both_directions_links_and_threads(self):
        source = {'id': ISSUE_ID, 'identifier': ISSUE}
        target = {'id': SECOND_ID, 'identifier': SECOND}
        outgoing = {'id': LINK_ID, 'type': 'blocks', 'issue': source, 'relatedIssue': target}
        incoming = {'id': ROOT_ID, 'type': 'duplicate', 'issue': target, 'relatedIssue': source}
        link = {'id': LINK_ID, 'title': 'Report', 'url': 'https://example.org/result'}
        self.fixture.data('LinearGet', 'issue', detail(
            priority=2.0, parent=target, relations=page([outgoing]), inverseRelations=page([incoming], 'more'),
            attachments=page([link]), comments=page([{'id': COMMENT_ID, 'parentId': ROOT_ID}])))
        got = self.call('get ' + ISSUE)
        self.assertEqual((got['priority'], got['parent']), (2, target))
        self.assertEqual(got['relations'], [
            {'id': LINK_ID, 'type': 'blocks', 'source': source, 'target': target},
            {'id': ROOT_ID, 'type': 'duplicate', 'source': target, 'target': source}])
        self.assertTrue(got['relations_truncated'])
        self.assertEqual(got['attachments'], [link])
        self.assertFalse(got['attachments_truncated'])
        self.assertEqual(got['comments']['items'][0]['parent'], ROOT_ID)

    def test_attachment_and_relation_refuse_a_forbidden_source(self):
        self.linked_issues(other_team=OTHER)
        self.assertEqual(self.write('attach', id=SECOND, title='Link', url='https://example.org').get('error'),
                         'write_team_forbidden')
        self.assertEqual(self.write('relate', id=SECOND, type='blocks', related=ISSUE).get('error'),
                         'write_team_forbidden')
        self.assertEqual(self.fixture.mutations(), [])

    def test_invalid_write_fields_send_no_queries(self):
        for priority in (True, -1, 5, 'high'):
            self.assertEqual(self.write('update', id=ISSUE, priority=priority)['error'], 'invalid_request')
        self.assertEqual(self.write('relate', id=ISSUE, type='similar', related=SECOND)['error'], 'invalid_request')
        self.assertEqual(self.write('attach', id=ISSUE, title='Link', url='file:///etc')['error'], 'invalid_request')
        self.assertEqual(self.fixture.seen, [])

    def test_new_writes_check_role_and_never_retry_a_lost_answer(self):
        self.comment_target()
        self.linked_issues()
        cases = [('LinearUpdate', dict(method='update', id=ISSUE, add_labels=[LABEL])),
                 ('LinearEditComment', dict(method='edit_comment', comment_id=COMMENT_ID, body='Edit')),
                 ('LinearComment', dict(method='comment', id=ISSUE, parent=COMMENT_ID, body='Reply')),
                 ('LinearRelate', dict(method='relate', id=ISSUE, type='duplicate', related=SECOND)),
                 ('LinearAttach', dict(method='attach', id=ISSUE, title='Link', url='https://example.org'))]
        for _, args in cases:
            self.assertEqual(self.call(args, config={**self.config, 'write_teams': [TEAM]}).get('error'),
                             'write_role_required')
            self.assertEqual(self.call(args, roles=['write']).get('error'), 'write_teams_required')
        self.assertEqual(self.fixture.seen, [])
        for name, args in cases:
            self.fixture.routes[name] = http.client.RemoteDisconnected()
            self.assertEqual(self.write(**args).get('error'), 'outcome_unknown', name)
        self.assertEqual(self.fixture.mutations(), [name for name, _ in cases])

    def test_issue_and_fetch_project_the_same_markdown_detail_and_comments(self):
        expected = self.call('get example-123')
        got = self.call(f'fetch {URL}/a-short-slug?test=ok#comment')
        self.assertEqual(got, expected)
        self.assertEqual(got['identifier'], ISSUE)
        self.assertEqual(got['url'], URL)
        self.assertEqual(got['description'], '# Markdown\n\nA **detail**.')
        self.assertEqual(got['comments']['items'][0]['body'], '**Comment**')
        self.assertEqual(got['comments']['cursor'], 'comments-cursor')
        self.assertEqual(got['state']['id'], STATE)
        self.assertEqual(got['labels'][0]['name'], 'Example')
        self.assertEqual(got['assignee']['id'], USER)
        self.assertIsNone(got['project'])
        self.assertIsNone(got['completedAt'])
        self.assertEqual(self.fixture.operations(), ['LinearWorkspace', 'LinearGet'] * 2)
        self.assertEqual(self.fixture.closed, 4)

    def test_a_fetch_refuses_wrong_hosts_and_invalid_paths_before_any_query(self):
        for url in (f'https://linear.app.evil.invalid/{WORKSPACE}/issue/{ISSUE}',
                    f'https://user@linear.app/{WORKSPACE}/issue/{ISSUE}',
                    f'https://linear.app:443/{WORKSPACE}/issue/{ISSUE}',
                    f'http://linear.app/{WORKSPACE}/issue/{ISSUE}',
                    f'https://linear.app/{WORKSPACE}/issue/{ISSUE}%2fother',
                    f'https://linear.app/{WORKSPACE}/project/{ISSUE}',
                    'https://linear.app/other-workspace/issue/' + ISSUE):
            with self.subTest(url=url):
                code = self.call({'method': 'fetch', 'url': url}).get('error')
                self.assertIn(code, ('invalid_request', 'workspace_mismatch'))
        self.assertEqual(self.fixture.seen, [])

    def test_missing_or_invalid_workspace_or_key_and_mismatch_are_named(self):
        for config, key, code in (({}, KEY, 'workspace_required'),
                                  ({'workspace': 'https://linear.app'}, KEY, 'workspace_required'),
                                  (self.config, '', 'secret_required'),
                                  (self.config, 'bad\nheader', 'invalid_secret')):
            self.assertEqual(self.call('get ' + ISSUE, config=config, key=key)['error'], code)
        self.assertEqual(self.fixture.seen, [])
        self.fixture.data('LinearWorkspace', 'organization', {'urlKey': 'other-workspace'})
        got = self.call('get ' + ISSUE)
        self.assertEqual(got.get('error'), 'workspace_mismatch')
        self.assertEqual(self.fixture.operations(), ['LinearWorkspace'])
        status = self.call('', status=True)
        self.assertEqual((status['workspace'], status['verified'], status['error']),
                         (WORKSPACE, False, 'workspace_mismatch'))
        self.assertEqual(self.fixture.operations(), ['LinearWorkspace', 'LinearWorkspace'])

    def test_status_without_key_or_workspace_answers_offline(self):
        no_key = self.call('', key='', status=True)
        self.assertEqual(no_key, {'workspace': WORKSPACE, 'verified': False,
                                  'error': 'secret_required', 'message': 'Set the agent Secret LINEAR_API_KEY.'})
        no_workspace = self.call('', config={}, key='', status=True)
        self.assertEqual((no_workspace['workspace'], no_workspace['verified'], no_workspace['error']),
                         (None, False, 'workspace_required'))
        self.assertEqual(self.fixture.seen, [])

    def test_status_success_and_help_diagnostics_use_actual_configuration(self):
        self.assertEqual(self.call('', status=True), {'workspace': WORKSPACE, 'verified': True})
        env = {'AGENT_BUS_CONFIG': json.dumps(self.config)}
        for ask in ('help', 'help-json', 'help-config', 'help-secret', 'status'):
            with self.subTest(ask=ask):
                proc = subprocess.run([sys.executable, '-B', linear.__file__], input='{}',
                                      capture_output=True, text=True,
                                      env={**env, 'AGENT_BUS_ASK': ask, 'LINEAR_API_KEY': KEY if ask != 'status' else ''},
                                      timeout=5, check=True)
                self.assertEqual(proc.stderr, '')
                if ask == 'help-json':
                    value = json.loads(proc.stdout)
                    self.assertEqual(value['workspace'], WORKSPACE)
                    self.assertNotIn('create', value['methods'])
                    self.assertIn('write_teams', value['config'])
                elif ask == 'help':
                    self.assertIn(f'Workspace: {WORKSPACE}', proc.stdout)
                elif ask == 'status':
                    self.assertFalse(json.loads(proc.stdout)['verified'])
                self.assertNotIn(KEY, proc.stdout)
        self.assertEqual(self.fixture.operations(), ['LinearWorkspace'])

    def test_packaged_help_and_status_work_outside_the_checkout_without_a_key(self):
        repo = Path(linear.__file__).resolve().parents[3]
        scratch = repo / 'tmp'
        scratch.mkdir(exist_ok=True)
        with tempfile.TemporaryDirectory(prefix='linear-package-', dir=scratch) as temp:
            root = Path(temp)
            package = root / 'agent'
            env = {'PATH': '/usr/bin:/bin', 'PYTHONDONTWRITEBYTECODE': '1'}
            pack = subprocess.run([str(Path(linear.__file__).with_name('package.sh')), str(package)],
                                  cwd=root, env=env, capture_output=True, text=True, check=True, timeout=5)
            self.assertEqual(pack.stderr, '')
            for relative in ('agent.json', 'env.dist', 'linear.py', 'queries.py',
                             'LICENSE.md', 'licenses/NOTICE.md', 'support/agents/protocol.json',
                             'support/agents/shared/metadata.py', 'support/agents/shared/provider_http.py'):
                self.assertTrue((package / relative).is_file(), relative)
            self.assertFalse((package / 'test_linear.py').exists())
            config = {'AGENT_BUS_CONFIG': json.dumps(self.config)}
            for ask in ('help-json', 'status'):
                proc = subprocess.run([sys.executable, '-B', str(package / 'linear.py')], cwd=root,
                                      input='{}', env={**env, **config, 'AGENT_BUS_ASK': ask},
                                      capture_output=True, text=True, check=True, timeout=5)
                self.assertEqual(proc.stderr, '')
                self.assertEqual(json.loads(proc.stdout)['workspace'], WORKSPACE)

    def test_search_uses_the_same_document_and_passes_all_text_as_variables(self):
        self.fixture.data('LinearSearch', 'searchIssues', page([]))
        plain, quoted = 'ordinary terms', 'test "\\query" } mutation { fake }'
        for text in (plain, quoted):
            self.assertEqual(self.call({'method': 'search', 'text': text, 'team': TEAM}), {'items': [], 'cursor': None})
        first, second = self.fixture.requests('LinearSearch')
        self.assertEqual(first['query'], second['query'])
        self.assertEqual(first['query'], queries.SEARCH)
        self.assertNotIn(quoted, second['query'])
        self.assertEqual(second['variables'], {'first': 20, 'after': None, 'term': quoted, 'team': TEAM})

    def test_pagination_retains_cursor_filters_and_excludes_unrequested_issue_data(self):
        def listing(variables):
            if variables['after'] is None:
                return HTTPReply({'data': {'issues': page([detail()], 'next-cursor')}})
            return HTTPReply({'data': {'issues': page([detail(identifier='EXAMPLE-124')])}})
        self.fixture.routes['LinearList'] = listing
        config = {**self.config, 'default_team': TEAM, 'max_items': 1}
        args = {'method': 'list', 'status': STATE}
        first = self.call(args, config=config)
        self.assertEqual(first['items'][0]['identifier'], ISSUE)
        self.assertNotIn('description', first['items'][0])
        self.assertNotIn('comments', first['items'][0])
        self.assertEqual(first['cursor'], 'next-cursor')
        second = self.call({**args, 'cursor': first['cursor']}, config=config)
        self.assertEqual(second['items'][0]['identifier'], 'EXAMPLE-124')
        self.assertIsNone(second['cursor'])
        run = self.fixture.requests('LinearList')
        self.assertEqual(run[0]['variables'], {'first': 1, 'after': None,
                                              'filter': {'team': {'id': {'eq': TEAM}}, 'state': {'id': {'eq': STATE}}}})
        self.assertEqual(run[1]['variables'], {**run[0]['variables'], 'after': 'next-cursor'})

    def test_metadata_collections_each_request_their_resource_and_page(self):
        for name, operation, field in (('teams', 'LinearTeams', 'teams'),
                                       ('statuses', 'LinearStatuses', 'workflowStates'),
                                       ('labels', 'LinearLabels', 'issueLabels'),
                                       ('projects', 'LinearProjects', 'projects'),
                                       ('users', 'LinearUsers', 'users')):
            with self.subTest(name=name):
                self.fixture.data(operation, field, page([{'id': TEAM, 'name': 'Example', 'key': 'EXAMPLE'}], 'next'))
                args = {'method': name, 'limit': 1, 'cursor': 'opaque'}
                if name in ('statuses', 'labels'):
                    args['team'] = TEAM
                got = self.call(args)
                self.assertEqual((got['items'][0]['id'], got['cursor']), (TEAM, 'next'))
                variables = self.fixture.requests(operation)[0]['variables']
                self.assertEqual((variables['first'], variables['after']), (1, 'opaque'))
                if name in ('statuses', 'labels'):
                    self.assertEqual(variables['filter'], {'team': {'id': {'eq': TEAM}}})

    def test_configured_count_and_utf8_byte_caps_bound_complete_json_answers(self):
        self.fixture.data('LinearList', 'issues', page([detail(), detail(identifier='EXAMPLE-124')]))
        result = self.call({'method': 'list'}, config={**self.config, 'max_items': 1})
        self.assertEqual(result.get('error'), 'response_too_large')
        self.assertEqual(self.fixture.requests('LinearList')[0]['variables']['first'], 1)
        result = self.call({'method': 'list', 'limit': 2}, config={**self.config, 'max_items': 1})
        self.assertEqual(result.get('error'), 'invalid_request')
        self.assertEqual(len(self.fixture.requests('LinearList')), 1)

        body = {'body': 'get ' + ISSUE}
        self.fixture.data('LinearGet', 'issue', detail(description=''))
        baseline = linear.answer(body, self.config, KEY, set())
        needed = 4096 - len(baseline.encode())
        content = 'a' * (needed - 2) + 'é'
        config = {**self.config, 'max_answer_bytes': 4096}
        self.fixture.data('LinearGet', 'issue', detail(description=content))
        self.assertEqual(len(linear.answer(body, config, KEY, set()).encode()), 4096)
        self.fixture.data('LinearGet', 'issue', detail(description=content + 'x'))
        self.assertEqual(self.call('get ' + ISSUE, config=config).get('error'), 'response_too_large')

    def test_upstream_size_and_errors_are_bounded_and_sanitized(self):
        self.fixture.routes['LinearGet'] = HTTPReply(b' ' * (linear.MAX_BYTES + 1))
        self.assertEqual(self.call('get ' + ISSUE)['error'], 'response_too_large')
        self.fixture.routes['LinearGet'] = HTTPReply({'errors': [{'message': KEY}], 'data': {'issue': detail(title=KEY)}})
        got = self.call('get ' + ISSUE)
        self.assertEqual(got.get('error'), 'linear_query_failed')
        self.assertNotIn(KEY, json.dumps(got))

    def test_key_is_used_only_for_authorization_and_scrubbed_from_success(self):
        self.fixture.data('LinearGet', 'issue', detail(title='echo ' + KEY, description=KEY))
        stdout, stderr = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(stdout), contextlib.redirect_stderr(stderr):
            got = self.call('get ' + ISSUE)
        self.assertEqual(got['title'], 'echo ***')
        self.assertEqual(got['description'], '***')
        self.assertNotIn(KEY, json.dumps(got) + stdout.getvalue() + stderr.getvalue())
        for _, _, path, headers, payload in self.fixture.seen:
            self.assertEqual(path, '/graphql')
            self.assertEqual(headers['Authorization'], KEY)
            self.assertNotIn(KEY, json.dumps(payload))
        self.assertEqual(len(self.fixture.seen), 2)

    def test_argument_errors_never_query_linear(self):
        for args in ('get 123', {'method': 'search', 'text': 'a' * 1025},
                     {'method': 'list', 'limit': True}, {'method': 'list', 'cursor': ''},
                     {'method': 'get', 'id': ISSUE, 'key': KEY},
                     {'method': 'update', 'id': ISSUE}, {'method': 'users', 'team': TEAM}):
            self.assertEqual(self.call(args)['error'], 'invalid_request')
        self.assertEqual(self.fixture.seen, [])

    def test_only_write_roles_with_an_allowed_team_send_mutations(self):
        self.mutation_responses()
        config = {**self.config, 'default_team': TEAM, 'write_teams': [TEAM]}
        create = {'method': 'create', 'title': 'Example', 'description': '# Heading', 'labels': []}
        update = {'method': 'update', 'id': ISSUE, 'status': STATE, 'assignee': None}
        comment = {'method': 'comment', 'id': ISSUE, 'body': '**Note**'}
        for args in (create, update, comment):
            self.assertEqual(self.call(args, config=config, roles=['guest']).get('error'), 'write_role_required')
            claimed = self.call({**args, 'role': 'write'}, config=config, roles=['guest'])
            self.assertEqual(claimed.get('error'), 'invalid_request')
        self.assertEqual(self.fixture.seen, [])
        for args, role in ((create, 'write'), (update, 'owner'), (comment, 'maintainer')):
            expected = {'identifier': ISSUE, 'url': URL}
            if args == comment:
                expected['comment_id'] = COMMENT_ID
            self.assertEqual(self.call(args, config=config, roles=[role]), expected)
        self.assertEqual(self.fixture.mutations(), ['LinearCreate', 'LinearUpdate', 'LinearComment'])
        self.assertEqual(self.fixture.requests('LinearCreate')[0]['variables'],
                         {'input': {'teamId': TEAM, 'title': 'Example', 'description': '# Heading', 'labelIds': []}})
        self.assertEqual(self.fixture.requests('LinearUpdate')[0]['variables'],
                         {'id': ISSUE_ID, 'input': {'stateId': STATE, 'assigneeId': None}})
        self.assertEqual(self.fixture.requests('LinearComment')[0]['variables'],
                         {'input': {'issueId': ISSUE_ID, 'body': '**Note**'}})

    def test_empty_and_unlisted_write_teams_send_zero_mutations(self):
        self.mutation_responses(team=OTHER)
        create = {'method': 'create', 'title': 'Example', 'team': OTHER}
        update = {'method': 'update', 'id': ISSUE, 'status': STATE}
        comment = {'method': 'comment', 'id': ISSUE, 'body': 'Example'}
        for args in (create, update, comment):
            self.assertEqual(self.call(args, roles=['write'])['error'], 'write_teams_required')
        self.assertEqual(self.fixture.seen, [])
        config = {**self.config, 'default_team': TEAM, 'write_teams': [TEAM]}
        for args in (create, update, comment):
            self.assertEqual(self.call(args, config=config, roles=['write']).get('error'), 'write_team_forbidden')
        self.assertEqual(self.fixture.mutations(), [])
        self.assertEqual(self.fixture.operations(), ['LinearWorkspace', 'LinearIssueTeam'] * 2)

    def test_an_issue_move_reported_by_the_mutation_returns_a_warning_and_current_url(self):
        self.mutation_responses()
        moved = {'identifier': 'MOVED-123', 'team': {'id': OTHER}}
        self.fixture.data('LinearUpdate', 'issueUpdate', {'success': True, 'issue': moved})
        self.fixture.data('LinearComment', 'commentCreate',
                          {'success': True, 'comment': {'id': COMMENT_ID, 'issue': moved}})
        config = {**self.config, 'write_teams': [TEAM]}
        update = self.call({'method': 'update', 'id': ISSUE, 'title': 'Example'}, config=config, roles=['write'])
        comment = self.call({'method': 'comment', 'id': ISSUE, 'body': 'Example'}, config=config, roles=['write'])
        expected = {'warning': 'write_team_changed', 'identifier': moved['identifier'],
                    'url': f'https://linear.app/{WORKSPACE}/issue/{moved["identifier"]}'}
        self.assertEqual(update, expected)
        self.assertEqual(comment, {**expected, 'comment_id': COMMENT_ID})
        self.assertEqual(self.fixture.operations(), ['LinearWorkspace', 'LinearIssueTeam', 'LinearUpdate',
                                                    'LinearWorkspace', 'LinearIssueTeam', 'LinearComment'])
        for operation in ('LinearUpdate', 'LinearComment'):
            self.assertIn('issue { identifier team { id } }', self.fixture.requests(operation)[0]['query'])

    def test_explicit_null_description_clears_but_omitted_is_unchanged(self):
        self.mutation_responses()
        success = self.fixture.routes['LinearUpdate']
        description = '# Existing Markdown'

        def update_description(variables):
            nonlocal description
            supplied = variables['input'].get('description')
            # Linear leaves the description alone if it receives null.
            if supplied is not None:
                description = supplied
            return success

        self.fixture.routes['LinearUpdate'] = update_description
        config = {**self.config, 'write_teams': [TEAM]}
        change = {'method': 'update', 'id': ISSUE, 'title': 'New title'}
        self.assertEqual(self.call(change, config=config, roles=['write'])['identifier'], ISSUE)
        self.assertEqual(description, '# Existing Markdown')
        self.assertNotIn('description', self.fixture.requests('LinearUpdate')[0]['variables']['input'])
        self.assertEqual(self.call({**change, 'description': None}, config=config, roles=['write'])['identifier'], ISSUE)
        self.assertEqual(description, '')
        self.assertEqual(self.fixture.requests('LinearUpdate')[1]['variables']['input']['description'], '')

    def test_workspace_mismatch_prevents_even_an_authorized_write(self):
        self.mutation_responses()
        self.fixture.data('LinearWorkspace', 'organization', {'urlKey': 'other-workspace'})
        got = self.call({'method': 'create', 'title': 'Example', 'team': TEAM},
                        config={**self.config, 'write_teams': [TEAM]}, roles=['write'])
        self.assertEqual(got.get('error'), 'workspace_mismatch')
        self.assertEqual(self.fixture.operations(), ['LinearWorkspace'])

    def test_lost_mutation_reply_is_unknown_with_no_retry(self):
        self.mutation_responses()
        success = self.fixture.routes['LinearCreate']

        def lost_first_reply(_):
            self.fixture.routes['LinearCreate'] = success
            return http.client.RemoteDisconnected(KEY)

        self.fixture.routes['LinearCreate'] = lost_first_reply
        got = self.call({'method': 'create', 'title': 'Example', 'team': TEAM},
                        config={**self.config, 'write_teams': [TEAM]}, roles=['write'])
        self.assertEqual(self.fixture.mutations(), ['LinearCreate'])
        self.assertEqual(got.get('error'), 'outcome_unknown')
        self.assertNotIn(KEY, json.dumps(got))

    def test_mutation_reports_definite_refusal_and_uncertain_response_differently(self):
        config = {**self.config, 'write_teams': [TEAM]}
        command = {'method': 'create', 'title': 'Example', 'team': TEAM}
        for response, code in ((HTTPReply(b'', 403), 'linear_forbidden'),
                               (HTTPReply(b'', 429), 'rate_limited'),
                               (HTTPReply(b'', 303), 'outcome_unknown'),
                               (HTTPReply(b'', 500), 'outcome_unknown'),
                               (HTTPReply({'data': {'issueCreate': {'success': True}}}), 'outcome_unknown'),
                               (HTTPReply({'data': {'issueCreate': {'success': False}}}), 'linear_refused')):
            self.fixture.routes['LinearCreate'] = response
            self.assertEqual(self.call(command, config=config, roles=['write'])['error'], code)
        self.assertEqual(self.fixture.mutations(), ['LinearCreate'] * 6)

    # Documented by Linear: HTTP 400 with extensions.code RATELIMITED.
    RATELIMITED = {'errors': [{'message': 'Rate limit exceeded', 'extensions': {'code': 'RATELIMITED'}}]}
    # ASSUMED shapes, pending the owner's live #linear check.
    MISSING = {'errors': [{'message': 'Entity not found: Issue', 'extensions': {'type': 'invalid input', 'code': 'INVALID_INPUT'}}],
               'data': None}
    REJECTED = {'errors': [{'message': 'stateId is not a state of this team', 'extensions': {'type': 'invalid input'}}],
                'data': None}

    def test_linears_rate_limit_code_is_a_rate_limit_on_any_status_with_a_retry_hint(self):
        self.mutation_responses()
        config = {**self.config, 'write_teams': [TEAM]}
        self.fixture.routes['LinearGet'] = HTTPReply(self.RATELIMITED, 400, {'X-RateLimit-Requests-Reset': '1000090500'})
        with patch.object(linear.time, 'time', return_value=1000000.0):
            got = self.call('get ' + ISSUE)
        self.assertEqual((got.get('error'), got.get('retry_after_seconds')), ('rate_limited', 91))
        self.fixture.routes['LinearGet'] = HTTPReply(self.RATELIMITED, 200)
        got = self.call('get ' + ISSUE)
        self.assertEqual(got.get('error'), 'rate_limited')
        self.assertNotIn('retry_after_seconds', got)
        self.fixture.routes['LinearGet'] = HTTPReply(b'', 429, {'Retry-After': '7'})
        self.assertEqual(self.call('get ' + ISSUE).get('retry_after_seconds'), 7)
        # A write Linear limited in its documented way executed nothing: a definite answer.
        self.fixture.routes['LinearCreate'] = HTTPReply(self.RATELIMITED, 400)
        got = self.call({'method': 'create', 'title': 'Example', 'team': TEAM}, config=config, roles=['write'])
        self.assertEqual(got.get('error'), 'rate_limited')
        # Any other 400 stays what it was.
        self.fixture.routes['LinearGet'] = HTTPReply({'errors': [{'message': 'bad', 'extensions': {'code': 'OTHER'}}]}, 400)
        self.assertEqual(self.call('get ' + ISSUE).get('error'), 'linear_refused')

    def test_an_unknown_issue_is_not_found_on_reads_and_before_a_write(self):
        config = {**self.config, 'write_teams': [TEAM]}
        self.mutation_responses()
        for reply in (HTTPReply(self.MISSING), HTTPReply(self.MISSING, 400), HTTPReply({'data': {'issue': None}})):
            self.fixture.routes['LinearGet'] = reply
            self.assertEqual(self.call('get ' + ISSUE).get('error'), 'not_found')
            self.assertEqual(self.call('fetch ' + URL).get('error'), 'not_found')
            self.fixture.routes['LinearIssueTeam'] = reply
            for change in ({'method': 'update', 'id': ISSUE, 'title': 'New'}, {'method': 'comment', 'id': ISSUE, 'body': 'Note'}):
                self.assertEqual(self.call(change, config=config, roles=['write']).get('error'), 'not_found')
        self.assertEqual(self.fixture.mutations(), [])
        # Only an issue lookup reads "not found" out of an error; a list does not.
        self.fixture.routes['LinearList'] = HTTPReply(self.MISSING)
        self.assertEqual(self.call({'method': 'list'}).get('error'), 'linear_query_failed')
        # A lookup error that is not "not found", alone or beside one, is still a failed query.
        mixed = {'errors': self.MISSING['errors'] + [{'message': 'Internal error'}], 'data': None}
        self.fixture.routes['LinearGet'] = HTTPReply(mixed)
        self.assertEqual(self.call('get ' + ISSUE).get('error'), 'linear_query_failed')

    def test_only_an_explicit_input_refusal_says_a_write_was_not_made(self):
        config = {**self.config, 'write_teams': [TEAM]}
        self.mutation_responses()
        change = {'method': 'update', 'id': ISSUE, 'status': STATE}
        self.fixture.routes['LinearUpdate'] = HTTPReply(self.REJECTED)
        got = self.call(change, config=config, roles=['write'])
        self.assertEqual(got.get('error'), 'linear_refused')
        self.assertIn('Nothing was written', got.get('message'))
        other = {'message': 'Internal error', 'extensions': {'type': 'internal error'}}
        for errors in ([other], self.REJECTED['errors'] + [other], self.REJECTED['errors'] + ['not an object'],
                       [{'message': 'no extensions'}]):
            self.fixture.routes['LinearUpdate'] = HTTPReply({'errors': errors, 'data': None})
            self.assertEqual(self.call(change, config=config, roles=['write']).get('error'), 'outcome_unknown', errors)

    def test_a_write_that_may_have_happened_is_never_called_unmade(self):
        config = {**self.config, 'write_teams': [TEAM]}
        self.mutation_responses()
        change = {'method': 'update', 'id': ISSUE, 'status': STATE}
        done = {'issueUpdate': {'success': True, 'issue': {'identifier': ISSUE, 'team': {'id': TEAM}}}}
        limited, rejected = self.RATELIMITED['errors'], self.REJECTED['errors']
        for name, reply in (
                ('a result beside a rate-limit error', HTTPReply({'data': done, 'errors': limited})),
                ('a rate-limit body on a gateway error', HTTPReply(self.RATELIMITED, 502)),
                ('a result beside input errors', HTTPReply({'data': done, 'errors': rejected})),
                ('a rate-limit code on a 200 with no result', HTTPReply(self.RATELIMITED, 200)),
                ('a result on a 400 rate limit', HTTPReply({'data': done, 'errors': limited}, 400)),
                ('a result on a 429', HTTPReply({'data': done}, 429)),
                ('a result on another 400', HTTPReply({'data': done, 'errors': rejected}, 400)),
                ('data that is not an object', HTTPReply({'data': [1], 'errors': rejected}))):
            self.fixture.routes['LinearUpdate'] = reply
            self.assertEqual(self.call(change, config=config, roles=['write']).get('error'), 'outcome_unknown', name)
        # With no result at all, the same answers are definite.
        for reply, code in ((HTTPReply({'data': {'issueUpdate': None}, 'errors': rejected}), 'linear_refused'),
                            (HTTPReply({'data': None, 'errors': limited}, 400), 'rate_limited')):
            self.fixture.routes['LinearUpdate'] = reply
            self.assertEqual(self.call(change, config=config, roles=['write']).get('error'), code)

    def test_a_write_that_never_connected_is_unavailable_not_unknown(self):
        config = {**self.config, 'write_teams': [TEAM]}
        self.mutation_responses()
        # Connections per call: 1 workspace check, 2 the mutation.
        self.fixture.unreachable = {2}
        got = self.call({'method': 'create', 'title': 'Example', 'team': TEAM}, config=config, roles=['write'])
        self.assertEqual(got.get('error'), 'linear_unavailable')
        self.assertEqual(self.fixture.mutations(), [])
        self.assertNotIn(KEY, json.dumps(got))

    def test_a_null_team_reads_the_whole_workspace_despite_a_default(self):
        config = {**self.config, 'default_team': TEAM}
        self.fixture.data('LinearList', 'issues', page([]))
        self.call({'method': 'list'}, config=config)
        self.call({'method': 'list', 'team': None}, config=config)
        scoped, wide = self.fixture.requests('LinearList')
        self.assertEqual(scoped['variables']['filter'], {'team': {'id': {'eq': TEAM}}})
        self.assertEqual(wide['variables']['filter'], {})
        got = self.call({'method': 'create', 'title': 'Example', 'team': None},
                        config={**config, 'write_teams': [TEAM]}, roles=['write'])
        self.assertEqual(got.get('error'), 'invalid_request')


if __name__ == '__main__':
    unittest.main()
