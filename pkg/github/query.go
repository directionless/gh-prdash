package github

const viewerQuery = `query { viewer { login } }`

const pullRequestsQuery = `query($owner: String!, $name: String!, $cursor: String) {
  repository(owner: $owner, name: $name) {
    pullRequests(first: 50, after: $cursor, states: OPEN, orderBy: {field: CREATED_AT, direction: ASC}) {
      pageInfo { hasNextPage endCursor }
      nodes {
        number title url createdAt isDraft additions deletions reviewDecision headRefOid
        author { login }
        milestone { title url dueOn }
        commits(last: 100) { nodes { commit { oid } } }
        reviews(last: 100) {
          nodes { author { login __typename } state body url submittedAt commit { oid } }
        }
        lastCommit: commits(last: 1) {
          nodes { commit { statusCheckRollup { contexts(first: 100) { nodes {
            __typename
            ... on CheckRun { name status conclusion startedAt checkSuite { workflowRun { workflow { name } } } }
            ... on StatusContext { context state }
          } } } } }
        }
      }
    }
  }
}`

const pullRequestQuery = `query($owner: String!, $name: String!, $n: Int!) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $n) {
      number title body url state headRefOid baseRefName
      author { login }
    }
  }
}`
