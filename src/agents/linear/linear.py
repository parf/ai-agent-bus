#!/usr/bin/env python3
"""A bounded Linear operation per runner message."""

import http.client
import json
import math
import os
from pathlib import Path
import re
import signal
import sys
import time
from urllib.parse import urlsplit

import queries

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE / 'support/agents/shared' if (HERE / 'support').exists() else HERE.parent / 'shared'))
from metadata import ASKS, answer as metadata_answer, dispatch
from provider_http import MAX_BYTES, arm_deadline, connect, scrub

ORIGIN = urlsplit('https://api.linear.app')
WORKSPACE_KEY = re.compile(r'[A-Za-z0-9][A-Za-z0-9_-]{0,127}')
UUID = re.compile(r'[0-9a-fA-F]{8}(?:-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}')
IDENTIFIER = re.compile(r'[A-Za-z][A-Za-z0-9]{0,31}-[1-9][0-9]{0,11}')
WRITES = {
    'create': (queries.CREATE, 'issueCreate'),
    'update': (queries.UPDATE, 'issueUpdate'),
    'comment': (queries.COMMENT, 'commentCreate'),
    'edit_comment': (queries.EDIT_COMMENT, 'commentUpdate'),
    'relate': (queries.RELATE, 'issueRelationCreate'),
    'attach': (queries.ATTACH, 'attachmentCreate'),
}
SCOPED_PAGES = {'list', 'search', 'statuses', 'labels'}
PAGES = {
    'list': (queries.LIST, 'issues'),
    'search': (queries.SEARCH, 'searchIssues'),
    'teams': (queries.TEAMS, 'teams'),
    'statuses': (queries.STATUSES, 'workflowStates'),
    'labels': (queries.LABELS, 'issueLabels'),
    'projects': (queries.PROJECTS, 'projects'),
    'users': (queries.USERS, 'users'),
}
EDIT_FIELDS = {'title', 'description', 'status', 'assignee', 'project', 'labels', 'priority', 'parent'}
UNKNOWN = 'Inspect the issue in Linear before resubmitting the write.'


class Refusal(Exception):
    def __init__(self, code, message, **extra):
        self.code, self.message, self.extra = code, message, extra
        super().__init__(message)

    def result(self):
        return {'error': self.code, 'message': self.message, **self.extra}


def invalid(message):
    return Refusal('invalid_request', message)


def malformed():
    return Refusal('invalid_response', 'Linear returned an invalid response.')


def unknown():
    return Refusal('outcome_unknown', UNKNOWN)


def error_list(parsed):
    errors = parsed.get('errors') if isinstance(parsed, dict) else None
    return [item for item in errors if isinstance(item, dict)] if isinstance(errors, list) else []


def extension(error, name):
    extensions = error.get('extensions')
    value = extensions.get(name) if isinstance(extensions, dict) else None
    return value if isinstance(value, str) else ''


def rate_limited(error):
    # Documented: HTTP 400 with extensions.code RATELIMITED.
    # https://linear.app/developers/rate-limiting
    return extension(error, 'code').upper() == 'RATELIMITED'


def invalid_input(error):
    # ASSUMED shape, pending the owner's live #linear check: Linear marks a
    # rejected input, an unknown entity included, as its "invalid input" error type.
    return extension(error, 'type').lower() == 'invalid input' or extension(error, 'code').upper() == 'INVALID_INPUT'


def entity_missing(error):
    # ASSUMED shape, pending the owner's live #linear check: an unknown issue
    # answers with an error whose message starts "Entity not found".
    message = error.get('message')
    return isinstance(message, str) and message.lower().startswith('entity not found')


def retry_hint(response, now):
    """Seconds until Linear's limit resets, when its headers say; bounded to its one-hour window."""
    seconds = None
    try:
        after = response.getheader('Retry-After')
        reset = response.getheader('X-RateLimit-Requests-Reset')
        if after and after.strip().isdigit():
            seconds = int(after.strip())
        elif reset and reset.strip().isdigit():
            seconds = math.ceil(int(reset.strip()) / 1000 - now)
    except (AttributeError, ValueError, OverflowError):
        return None
    return min(max(seconds, 1), 3600) if seconds is not None else None


def wire_json(value):
    return json.dumps(value, ensure_ascii=False, separators=(',', ':'))


def object_value(value):
    if not isinstance(value, dict):
        raise malformed()
    return value


def text_value(value, field, cap, *, blank=False):
    if (not isinstance(value, str) or not blank and not value.strip() or
            len(value.encode()) > cap or '\0' in value):
        raise invalid(f'{field} must be text within {cap} UTF-8 bytes.')
    return value


def uuid_value(value, field):
    if not isinstance(value, str) or not UUID.fullmatch(value):
        raise invalid(f'{field} must be a UUID from Linear.')
    return value.lower()


def issue_identifier(value):
    if isinstance(value, str) and IDENTIFIER.fullmatch(value):
        return value.upper()
    raise invalid('Use a Linear issue identifier such as TEAM-123 or an issue UUID.')


def issue_ref(value):
    if isinstance(value, str) and UUID.fullmatch(value):
        return value.lower()
    return issue_identifier(value)


def linear_url(value):
    if not isinstance(value, str) or len(value.encode()) > 2048 or re.search(r'[\x00-\x20\x7f\\]', value):
        raise invalid('Use an HTTPS URL on linear.app.')
    try:
        parts = urlsplit(value)
    except ValueError:
        raise invalid('Use an HTTPS URL on linear.app.') from None
    if parts.scheme != 'https' or parts.netloc.lower() != 'linear.app':
        raise invalid('Use an HTTPS URL on linear.app.')
    return parts


def url_issue(value, workspace):
    url = linear_url(value)
    path = url.path.rstrip('/').split('/')
    if (len(path) not in (4, 5) or path[2] != 'issue' or '%' in url.path or
            any(segment in ('', '.', '..') for segment in path[1:])):
        raise invalid('Use a Linear workspace issue URL.')
    if path[1] != workspace:
        raise Refusal('workspace_mismatch', 'The issue URL is from a different Linear workspace.')
    return issue_identifier(path[3])


def issue_url(workspace, identifier):
    return f'https://linear.app/{workspace}/issue/{identifier}'


def id_set(value, field):
    if not isinstance(value, list) or len(value) > 100:
        raise invalid(f'{field} must be a list of at most 100 Linear UUIDs.')
    return [uuid_value(item, field) for item in value]


def workspace_key(config):
    value = config.get('workspace') if isinstance(config, dict) else None
    return value if isinstance(value, str) and WORKSPACE_KEY.fullmatch(value) else None


def settings(config):
    if not isinstance(config, dict) or set(config) - {'workspace', 'default_team', 'max_items', 'max_answer_bytes', 'write_teams'}:
        raise Refusal('invalid_configuration', 'Check the documented Linear Configuration keys.')
    workspace = workspace_key(config)
    if not workspace:
        raise Refusal('workspace_required', 'Set workspace to the Linear workspace URL key.')
    team = config.get('default_team')
    count = config.get('max_items', 20)
    size = config.get('max_answer_bytes', 65536)
    if type(count) is not int or not 1 <= count <= 100:
        raise Refusal('invalid_configuration', 'max_items must be an integer from 1 to 100.')
    if type(size) is not int or not 4096 <= size <= 262144:
        raise Refusal('invalid_configuration', 'max_answer_bytes must be an integer from 4096 to 262144.')
    try:
        default_team = uuid_value(team, 'default_team') if team is not None else None
        write_teams = set(id_set(config.get('write_teams', []), 'write_teams'))
    except Refusal as error:
        raise Refusal('invalid_configuration', error.message) from None
    return workspace, default_team, count, size, write_teams


def request_body(body):
    text_value(body, 'request', 65536)
    if body.lstrip().startswith('{'):
        value = json.loads(body)
        if not isinstance(value, dict):
            raise invalid('Use a JSON object with a method.')
        return value
    words = body.strip().split(maxsplit=1)
    if len(words) != 2 or words[0] not in ('get', 'fetch'):
        raise invalid('Use get <ID>, fetch <URL> or a JSON object with a method.')
    field = 'id' if words[0] == 'get' else 'url'
    return {'method': words[0], field: words[1]}


def fields(value, allowed):
    if set(value) - allowed - {'method'}:
        raise invalid('This method received an unknown field.')


def page_args(value, max_items):
    limit = value.get('limit', max_items)
    if type(limit) is not int or not 1 <= limit <= max_items:
        raise invalid(f'limit must be an integer from 1 to {max_items}.')
    cursor = value.get('cursor')
    if cursor is not None:
        text_value(cursor, 'cursor', 2048)
    return {'first': limit, 'after': cursor}


def team_for(value, default_team):
    # An explicit null asks for no team: workspace-wide reads despite a default.
    if 'team' in value and value['team'] is None:
        return None
    return uuid_value(value['team'], 'team') if 'team' in value else default_team


def team_filter(team):
    return {'team': {'id': {'eq': team}}} if team else {}


def issue_edits(value):
    result = {}
    for field, provider in [('status', 'stateId'), ('assignee', 'assigneeId'), ('project', 'projectId')]:
        if field in value:
            result[provider] = None if value[field] is None and field != 'status' else uuid_value(value[field], field)
    if 'title' in value:
        result['title'] = text_value(value['title'], 'title', 512)
    if 'description' in value:
        raw = value['description']
        result['description'] = '' if raw is None else text_value(raw, 'description', 32768, blank=True)
    if 'priority' in value:
        priority = value['priority']
        if type(priority) is not int or not 0 <= priority <= 4:
            raise invalid('priority must be an integer from 0 (none) to 4 (low).')
        result['priority'] = priority
    if 'parent' in value:
        result['parentId'] = None if value['parent'] is None else issue_ref(value['parent'])
    if 'labels' in value:
        result['labelIds'] = id_set(value['labels'], 'labels')
    return result


def prepare(value, workspace, default_team, max_items):
    method = value.get('method')
    if not isinstance(method, str):
        raise invalid('Use a Linear method name.')
    if method in ('get', 'fetch'):
        field = 'id' if method == 'get' else 'url'
        fields(value, {field, 'limit', 'cursor'})
        issue = issue_ref(value.get(field)) if method == 'get' else url_issue(value.get(field), workspace)
        return method, {'id': issue, 'details': max_items, **page_args(value, max_items)}
    if method in PAGES:
        allowed = {'limit', 'cursor'}
        if method in SCOPED_PAGES:
            allowed.add('team')
        if method == 'list':
            allowed.add('status')
        if method == 'search':
            allowed.add('text')
        fields(value, allowed)
        variables = page_args(value, max_items)
        team = team_for(value, default_team) if method in SCOPED_PAGES else None
        if method in ('list', 'statuses', 'labels'):
            variables['filter'] = team_filter(team)
        if method == 'list' and 'status' in value:
            variables['filter']['state'] = {'id': {'eq': uuid_value(value['status'], 'status')}}
        if method == 'search':
            variables.update(term=text_value(value.get('text'), 'text', 1024), team=team)
        return method, variables
    if method == 'create':
        fields(value, EDIT_FIELDS | {'team'})
        data = issue_edits(value)
        team = team_for(value, default_team)
        if 'title' not in data or not team:
            raise invalid('create requires a title and a Linear team.')
        return method, {'input': {**data, 'teamId': team}}
    if method == 'update':
        fields(value, EDIT_FIELDS | {'id', 'add_labels', 'remove_labels', 'if_updated_at'})
        data = issue_edits(value)
        if 'labels' in value and ('add_labels' in value or 'remove_labels' in value):
            raise invalid('Do not combine labels with add_labels or remove_labels.')
        added = id_set(value.get('add_labels', []), 'add_labels')
        removed = id_set(value.get('remove_labels', []), 'remove_labels')
        if set(added).intersection(removed):
            raise invalid('A label cannot be added and removed in the same update.')
        if added:
            data['addedLabelIds'] = added
        if removed:
            data['removedLabelIds'] = removed
        if not data:
            raise invalid('update needs at least one field to change.')
        variables = {'id': issue_ref(value.get('id')), 'input': data}
        if 'if_updated_at' in value:
            variables['if_updated_at'] = text_value(value['if_updated_at'], 'if_updated_at', 64)
        return method, variables
    if method in ('comment', 'edit_comment'):
        fields(value, {'id', 'body', 'parent'} if method == 'comment' else {'comment_id', 'body'})
        data = {'body': text_value(value.get('body'), 'body', 32768)}
        if method == 'edit_comment':
            return method, {'id': uuid_value(value.get('comment_id'), 'comment_id'), 'input': data}
        if 'parent' in value:
            data['parentId'] = uuid_value(value['parent'], 'parent')
        return method, {'id': issue_ref(value.get('id')), 'input': data}
    if method == 'relate':
        fields(value, {'id', 'type', 'related'})
        if value.get('type') not in ('related', 'blocks', 'duplicate'):
            raise invalid('type must be related, blocks or duplicate.')
        return method, {'id': issue_ref(value.get('id')), 'input': {
            'type': value['type'], 'relatedIssueId': issue_ref(value.get('related'))}}
    if method == 'attach':
        fields(value, {'id', 'title', 'url'})
        url = text_value(value.get('url'), 'url', 2048)
        parts = urlsplit(url)
        if parts.scheme not in ('http', 'https') or not parts.hostname or re.search(r'[\x00-\x20\x7f\\]', url):
            raise invalid('Use an HTTP or HTTPS attachment URL.')
        return method, {'id': issue_ref(value.get('id')), 'input': {
            'url': url, 'title': text_value(value.get('title'), 'title', 2048)}}
    raise invalid('Unknown Linear method.')


def check_key(key):
    if not key:
        raise Refusal('secret_required', 'Set the agent Secret LINEAR_API_KEY.')
    if not re.fullmatch(r'[!-~]{1,512}', key):
        raise Refusal('invalid_secret', 'Check the agent Secret LINEAR_API_KEY.')


class Linear:
    def __init__(self, key, end):
        self.key, self.end = key, end
        self.mutation_started = False

    def query(self, document, variables, *, write=False, missing=False):
        remaining = self.end - time.monotonic()
        if remaining <= 0:
            raise TimeoutError()
        connection = connect(ORIGIN, remaining)
        try:
            payload = wire_json({'query': document, 'variables': variables}).encode()
            # Connect first: a name or connection failure sent nothing, so a
            # write that fails here is refused, never reported as unknown.
            connection.connect()
            if write:
                self.mutation_started = True
            connection.request('POST', '/graphql', payload, {
                'Authorization': self.key, 'Content-Type': 'application/json',
            })
            response = connection.getresponse()
            status = response.status
            ok = 200 <= status < 300
            try:
                raw = response.read(MAX_BYTES + 1)
            except TimeoutError:
                raise
            except (OSError, http.client.HTTPException):
                if ok:
                    raise
                raw = b''
            parsed = None
            if len(raw) <= MAX_BYTES:
                try:
                    parsed = json.loads(raw)
                except (ValueError, UnicodeError, RecursionError):
                    if ok:
                        raise
            errors = error_list(parsed)
            limited = any(rate_limited(error) for error in errors)
            # A write is called unmade only when the answer carries no mutation
            # result at all; errors beside a result leave it unknown.
            data = parsed.get('data') if isinstance(parsed, dict) else None
            unwritten = data is None or isinstance(data, dict) and all(item is None for item in data.values())
            if write:
                if 300 <= status < 400 or status == 408 or status >= 500:
                    raise unknown()
                # Linear's documented rate-limit answers only; its code on any other status proves nothing.
                limited = status == 429 or status == 400 and limited
                if limited and not unwritten:
                    raise unknown()
            # On a read Linear's own code names a rate limit on any status.
            if status == 429 or limited:
                hint = retry_hint(response, time.time())
                extra = {'retry_after_seconds': hint} if hint else {}
                raise Refusal('rate_limited', 'Linear rate limited the request. Retry after its limit resets, within the hour.', **extra)
            if status in (401, 403):
                raise Refusal('linear_forbidden', 'Linear refused this key or operation.')
            if missing and errors and all(entity_missing(error) for error in errors):
                raise Refusal('not_found', 'Linear did not find that issue or comment.')
            if not ok:
                if write and not unwritten:
                    raise unknown()
                raise Refusal('linear_refused', f'Linear returned HTTP {status}.')
            if len(raw) > MAX_BYTES:
                if write:
                    raise unknown()
                raise Refusal('response_too_large', 'The Linear response exceeds 1 MiB. Request a smaller page.')
            parsed = object_value(parsed)
            if parsed.get('errors'):
                if write:
                    # Only an explicit input refusal, on every error and with no result, means nothing was written.
                    if unwritten and errors and len(errors) == len(parsed['errors']) and all(invalid_input(error) for error in errors):
                        raise Refusal('linear_refused', 'Linear refused the write as invalid input. Nothing was written.')
                    raise unknown()
                raise Refusal('linear_query_failed', 'Linear did not complete the query.')
            return object_value(parsed.get('data'))
        except TimeoutError:
            raise
        except (OSError, http.client.HTTPException):
            if write and self.mutation_started:
                raise unknown() from None
            raise Refusal('linear_unavailable', 'The Linear connection failed.') from None
        except (ValueError, UnicodeError, RecursionError):
            if write:
                raise unknown() from None
            raise malformed() from None
        except Refusal as error:
            if write and error.code == 'invalid_response':
                raise unknown() from None
            raise
        finally:
            connection.close()

    def verify(self, workspace):
        identity = self.query(queries.WORKSPACE, {})
        organization = object_value(identity.get('organization'))
        key = organization.get('urlKey')
        if not isinstance(key, str) or not WORKSPACE_KEY.fullmatch(key):
            raise malformed()
        if key != workspace:
            raise Refusal('workspace_mismatch', 'The Linear key belongs to a different workspace.')


def strings(node, *names):
    node = object_value(node)
    result = {name: node.get(name) for name in names}
    if any(value is not None and not isinstance(value, str) for value in result.values()):
        raise malformed()
    return result


def named(node, *extra):
    return None if node is None else strings(node, 'id', 'name', *extra)


def response_identifier(value):
    try:
        return issue_identifier(value)
    except Refusal:
        raise malformed() from None


def response_uuid(value):
    try:
        return uuid_value(value, 'id')
    except Refusal:
        raise malformed() from None


def summary(node, workspace):
    result = strings(node, 'id', 'title', 'createdAt', 'updatedAt', 'completedAt')
    identifier = response_identifier(node.get('identifier'))
    result.update(identifier=identifier, url=issue_url(workspace, identifier),
                  state=named(node.get('state'), 'type'),
                  assignee=named(node.get('assignee')), project=named(node.get('project')),
                  team=named(node.get('team'), 'key'))
    return result


def collection(value, limit):
    page = object_value(value)
    nodes = page.get('nodes')
    if not isinstance(nodes, list):
        raise malformed()
    if len(nodes) > limit:
        raise Refusal('response_too_large', 'Linear returned more items than the page limit.')
    info = object_value(page.get('pageInfo'))
    if type(info.get('hasNextPage')) is not bool:
        raise malformed()
    return nodes, info


def page_result(value, limit, select):
    nodes, info = collection(value, limit)
    cursor = info.get('endCursor') if info['hasNextPage'] else None
    if info['hasNextPage'] and (not isinstance(cursor, str) or not cursor.strip() or '\0' in cursor or len(cursor.encode()) > 2048):
        raise malformed()
    return {'items': [select(object_value(item)) for item in nodes], 'cursor': cursor}


def comment_fields(node):
    parent = node.get('parentId')
    return {**strings(node, 'id', 'body', 'createdAt', 'updatedAt'), 'author': named(node.get('user')),
            'parent': response_uuid(parent) if parent is not None else None}


def relation_fields(node):
    return {**strings(node, 'id', 'type'), 'source': strings(node.get('issue'), 'id', 'identifier'),
            'target': strings(node.get('relatedIssue'), 'id', 'identifier')}


def detail(node, workspace, variables):
    if node is None:
        raise Refusal('not_found', 'Linear did not find that issue.')
    result = summary(object_value(node), workspace)
    limit = variables['details']
    labels, info = collection(node.get('labels'), limit)
    outgoing, out_info = collection(node.get('relations'), limit)
    incoming, in_info = collection(node.get('inverseRelations'), limit)
    attachments, link_info = collection(node.get('attachments'), limit)
    priority = node.get('priority')
    if type(priority) not in (int, float) or priority not in range(5):
        raise malformed()
    parent = node.get('parent')
    return {**result, **strings(node, 'description'), 'priority': int(priority),
            'parent': strings(parent, 'id', 'identifier') if parent is not None else None,
            'relations': [relation_fields(item) for item in outgoing + incoming],
            'relations_truncated': out_info['hasNextPage'] or in_info['hasNextPage'],
            'attachments': [strings(item, 'id', 'url', 'title') for item in attachments],
            'attachments_truncated': link_info['hasNextPage'],
            'labels': [strings(item, 'id', 'name') for item in labels], 'labels_truncated': info['hasNextPage'],
            'comments': page_result(node.get('comments'), variables['first'], comment_fields)}


def select_row(method, row, workspace):
    if method in ('list', 'search'):
        return summary(row, workspace)
    if method == 'teams':
        return strings(row, 'id', 'key', 'name')
    if method in ('statuses', 'labels'):
        extra = ('type',) if method == 'statuses' else ()
        return {**strings(row, 'id', 'name', *extra), 'team': named(row.get('team'), 'key')}
    if method == 'projects':
        result = strings(row, 'id', 'name', 'url')
        if result['url']:
            try:
                url = linear_url(result['url'])
                if not url.path.startswith('/' + workspace + '/project/'):
                    result['url'] = None
            except Refusal:
                result['url'] = None
        return {**result, 'status': named(row.get('status'), 'type')}
    return strings(row, 'id', 'name')


def require_team(team, allowed):
    if team not in allowed:
        raise Refusal('write_team_forbidden', 'The target team is outside Configuration write_teams.')


def check_issue_team(issue, allowed):
    team = object_value(object_value(issue).get('team'))
    require_team(response_uuid(team.get('id')), allowed)


def writable_issue(client, ref, allowed):
    issue = client.query(queries.ISSUE_TEAM, {'id': ref}, missing=True).get('issue')
    if issue is None:
        raise Refusal('not_found', 'Linear did not find that issue.')
    check_issue_team(issue, allowed)
    return response_uuid(issue.get('id')), issue


def check_old_parent(client, issue_id, issue, allowed):
    if issue.get('parent') is not None:
        check_issue_team(issue['parent'], allowed)
        return
    # Linear also returns null for an inaccessible parent. Only the filter
    # distinguishes a top-level issue from a sub-issue with a hidden parent.
    data = client.query(queries.TOP_LEVEL, {'id': issue_id})
    if object_value(data.get('issues')).get('nodes') != [{'id': issue_id}]:
        raise Refusal('write_team_forbidden', 'Cannot verify the current parent team.')


def check_comment(client, comment_id, allowed, *, reply_to=None):
    data = client.query(queries.COMMENT_TARGET, {'id': comment_id}, missing=True)
    comment = data.get('comment')
    if comment is None:
        raise Refusal('not_found', 'Linear did not find that comment.')
    if response_uuid(object_value(comment).get('id')) != comment_id:
        raise malformed()
    issue = comment.get('issue')
    if issue is None:
        raise invalid('Use a comment on a Linear issue.')
    check_issue_team(issue, allowed)
    issue_id = response_uuid(issue.get('id'))
    if reply_to is not None:
        if issue_id != reply_to:
            raise invalid('The parent comment belongs to another issue.')
        # Linear threads are flat. Even a reply points to the thread root.
        return response_uuid(comment['parentId']) if comment.get('parentId') is not None else comment_id
    viewer = response_uuid(object_value(data.get('viewer')).get('id'))
    author = comment.get('user')
    if author is None or response_uuid(object_value(author).get('id')) != viewer:
        raise Refusal('comment_author_required', 'Only the Linear user who wrote the comment can edit it.')


def write_variables(client, method, variables, allowed):
    data = variables['input']
    if method == 'edit_comment':
        check_comment(client, variables['id'], allowed)
        return variables
    if method != 'create':
        issue_id, issue = writable_issue(client, variables['id'], allowed)
    if method in ('create', 'update'):
        if method == 'update':
            if 'if_updated_at' in variables and issue.get('updatedAt') != variables['if_updated_at']:
                raise Refusal('issue_changed', 'The issue changed. Read it again with get before updating.')
            if 'parentId' in data:
                check_old_parent(client, issue_id, issue, allowed)
        if data.get('parentId') is not None:
            data['parentId'], _ = writable_issue(client, data['parentId'], allowed)
        return {'id': issue_id, 'input': data} if method == 'update' else variables
    if method == 'comment' and 'parentId' in data:
        data['parentId'] = check_comment(client, data['parentId'], allowed, reply_to=issue_id)
    if method == 'relate':
        data['relatedIssueId'], _ = writable_issue(client, data['relatedIssueId'], allowed)
        if data['relatedIssueId'] == issue_id:
            raise invalid('A relation needs two different issues.')
    return {'input': {**data, 'issueId': issue_id}}


def write(client, method, variables, workspace, allowed):
    document, field = WRITES[method]
    params = write_variables(client, method, variables, allowed)
    result = client.query(document, params, write=True)
    try:
        outcome = object_value(result.get(field))
        if outcome.get('success') is False:
            raise Refusal('linear_refused', 'Linear refused the write.')
        if outcome.get('success') is not True:
            raise malformed()
        extra = {}
        related = None
        if method in ('comment', 'edit_comment'):
            outcome = object_value(outcome.get('comment'))
            extra['comment_id'] = response_uuid(outcome.get('id'))
        elif method == 'relate':
            outcome = object_value(outcome.get('issueRelation'))
            extra['relation_id'] = response_uuid(outcome.get('id'))
            related = outcome.get('relatedIssue')
        elif method == 'attach':
            outcome = object_value(outcome.get('attachment'))
            extra['attachment_id'] = response_uuid(outcome.get('id'))
        issue = object_value(outcome.get('issue'))
        identifier = response_identifier(issue.get('identifier'))
        for item in (issue, related):
            team = item.get('team') if isinstance(item, dict) else None
            observed = team.get('id') if isinstance(team, dict) else None
            if isinstance(observed, str) and UUID.fullmatch(observed) and observed.lower() not in allowed:
                extra['warning'] = 'write_team_changed'
        return {'identifier': identifier, 'url': issue_url(workspace, identifier), **extra}
    except Refusal as error:
        if error.code == 'invalid_response':
            raise unknown() from None
        raise


def execute(envelope, config, key, roles, *, status=False):
    workspace, default_team, max_items, max_bytes, write_teams = settings(config)
    if not status:
        value = request_body(envelope.get('body'))
        method, variables = prepare(value, workspace, default_team, max_items)
        if method in WRITES:
            if not roles.intersection({'owner', 'maintainer', 'write'}):
                raise Refusal('write_role_required', 'This method requires the Linear write role.')
            if not write_teams:
                raise Refusal('write_teams_required', 'Set Configuration write_teams to enable Linear writes.')
            if method == 'create':
                require_team(variables['input']['teamId'], write_teams)
    check_key(key)
    timer, remaining = arm_deadline(envelope, 30)
    client = Linear(key, time.monotonic() + remaining)
    try:
        client.verify(workspace)
        if status:
            return {'workspace': workspace, 'verified': True}
        if method in ('get', 'fetch'):
            result = detail(client.query(queries.GET, variables, missing=True).get('issue'), workspace, variables)
        elif method in WRITES:
            result = write(client, method, variables, workspace, write_teams)
        else:
            document, name = PAGES[method]
            page = client.query(document, variables).get(name)
            result = page_result(page, variables['first'], lambda row: select_row(method, row, workspace))
        output = wire_json(scrub(result, key))
        if len(output.encode()) > max_bytes:
            raise Refusal('response_too_large', 'The answer exceeds max_answer_bytes. Request a smaller page or open the issue in Linear.')
        return output
    except TimeoutError:
        if client.mutation_started:
            raise unknown() from None
        raise
    finally:
        signal.setitimer(signal.ITIMER_REAL, 0)
        signal.signal(signal.SIGALRM, timer)


def answer(envelope, config, key, roles, *, status=False):
    try:
        result = execute(envelope, config, key, roles, status=status)
        return wire_json(scrub(result, key)) if status else result
    except Refusal as error:
        result = error.result()
    except TimeoutError:
        result = {'error': 'timeout', 'message': 'The Linear request timed out.'}
    except (TypeError, ValueError, UnicodeError, RecursionError):
        result = invalid('Invalid Linear request or Configuration.').result()
    if status:
        result.update(workspace=workspace_key(config), verified=False)
    return wire_json(scrub(result, key))


def read_config():
    try:
        return json.loads(os.environ.get('AGENT_BUS_CONFIG', '{}'))
    except (ValueError, RecursionError):
        return None


def main():
    key = os.environ.get('LINEAR_API_KEY', '')
    config = read_config()
    roles = {name[8:].lower() for name, value in os.environ.items() if name.startswith('AB_ROLE_') and value == '1'}
    ask = os.environ.get('AGENT_BUS_ASK')
    def describe(kind):
        rendered = metadata_answer(HERE, kind, roles=roles)
        workspace = workspace_key(config)
        if kind == 'help':
            rendered += '\nWorkspace: ' + (workspace or 'not configured')
        elif kind == 'help-json':
            return wire_json(scrub({**json.loads(rendered), 'workspace': workspace}, key))
        return scrub(rendered, key)

    def run(status=False):
        try:
            raw = sys.stdin.buffer.read(MAX_BYTES + 1)
            if len(raw) > MAX_BYTES:
                raise ValueError()
            envelope = json.loads(raw) if raw else {}
            if not isinstance(envelope, dict):
                raise ValueError()
        except (ValueError, RecursionError):
            return wire_json(invalid('Expected a bounded runner envelope.').result())
        return answer(envelope, config, key, roles, status=status)

    handlers = {kind: lambda kind=kind: describe(kind) for kind in ASKS}
    handlers['status'] = lambda: run(status=True)
    result = dispatch(HERE, ask, handlers=handlers, roles=roles)
    print(run() if result is None else result)


if __name__ == '__main__':
    main()
