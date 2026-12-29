"""Static Linear GraphQL operations. Request values travel in variables."""

WORKSPACE = "query LinearWorkspace { organization { urlKey } }"
ISSUE_SUMMARY = """
  id identifier title createdAt updatedAt completedAt
  state { id name type }
  assignee { id name }
  project { id name }
  team { id key name }
"""
PAGE_INFO = "pageInfo { hasNextPage endCursor }"

GET = """
query LinearGet($id: String!, $first: Int!, $details: Int!, $after: String) {
  issue(id: $id) {
""" + ISSUE_SUMMARY + """
    description priority parent { id identifier }
    relations(first: $details) {
      nodes { id type issue { id identifier } relatedIssue { id identifier } }
      pageInfo { hasNextPage }
    }
    inverseRelations(first: $details) {
      nodes { id type issue { id identifier } relatedIssue { id identifier } }
      pageInfo { hasNextPage }
    }
    attachments(first: $details) {
      nodes { id title url }
      pageInfo { hasNextPage }
    }
    labels(first: $details) {
      nodes { id name }
      pageInfo { hasNextPage }
    }
    comments(first: $first, after: $after) {
      nodes { id parentId body createdAt updatedAt user { id name } }
""" + PAGE_INFO + """
    }
  }
}
"""
LIST = """
query LinearList($first: Int!, $after: String, $filter: IssueFilter!) {
  issues(first: $first, after: $after, filter: $filter, orderBy: updatedAt) {
    nodes {
""" + ISSUE_SUMMARY + """
    }
""" + PAGE_INFO + """
  }
}
"""
SEARCH = """
query LinearSearch($first: Int!, $after: String, $term: String!, $team: String) {
  searchIssues(first: $first, after: $after, term: $term, teamId: $team) {
    nodes {
""" + ISSUE_SUMMARY + """
    }
""" + PAGE_INFO + """
  }
}
"""
TEAMS = """
query LinearTeams($first: Int!, $after: String) {
  teams(first: $first, after: $after) { nodes { id key name } """ + PAGE_INFO + """ }
}
"""
STATUSES = """
query LinearStatuses($first: Int!, $after: String, $filter: WorkflowStateFilter!) {
  workflowStates(first: $first, after: $after, filter: $filter) {
    nodes { id name type team { id key name } } """ + PAGE_INFO + """
  }
}
"""
LABELS = """
query LinearLabels($first: Int!, $after: String, $filter: IssueLabelFilter!) {
  issueLabels(first: $first, after: $after, filter: $filter) {
    nodes { id name team { id key name } } """ + PAGE_INFO + """
  }
}
"""
PROJECTS = """
query LinearProjects($first: Int!, $after: String) {
  projects(first: $first, after: $after) { nodes { id name url status { id name type } } """ + PAGE_INFO + """ }
}
"""
USERS = """
query LinearUsers($first: Int!, $after: String) {
  users(first: $first, after: $after, includeDisabled: false) { nodes { id name } """ + PAGE_INFO + """ }
}
"""
ISSUE_TEAM = """
query LinearIssueTeam($id: String!) {
  issue(id: $id) { id identifier updatedAt team { id } parent { team { id } } }
}
"""
TOP_LEVEL = """
query LinearTopLevel($id: ID!) {
  issues(first: 1, includeArchived: true, filter: {id: {eq: $id}, parent: {null: true}}) { nodes { id } }
}
"""
COMMENT_TARGET = """
query LinearCommentTarget($id: String!) {
  viewer { id }
  comment(id: $id) { id parentId user { id } issue { id identifier team { id } } }
}
"""
CREATE = """
mutation LinearCreate($input: IssueCreateInput!) {
  issueCreate(input: $input) { success issue { identifier } }
}
"""
UPDATE = """
mutation LinearUpdate($id: String!, $input: IssueUpdateInput!) {
  issueUpdate(id: $id, input: $input) { success issue { identifier team { id } } }
}
"""
COMMENT = """
mutation LinearComment($input: CommentCreateInput!) {
  commentCreate(input: $input) { success comment { id issue { identifier team { id } } } }
}
"""
EDIT_COMMENT = """
mutation LinearEditComment($id: String!, $input: CommentUpdateInput!) {
  commentUpdate(id: $id, input: $input) { success comment { id issue { identifier team { id } } } }
}
"""
RELATE = """
mutation LinearRelate($input: IssueRelationCreateInput!) {
  issueRelationCreate(input: $input) {
    success
    issueRelation { id issue { identifier team { id } } relatedIssue { team { id } } }
  }
}
"""
ATTACH = """
mutation LinearAttach($input: AttachmentCreateInput!) {
  attachmentCreate(input: $input) { success attachment { id issue { identifier team { id } } } }
}
"""
