package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/directionless/osquery-review-dashboard/pkg/config"
)

const ghost = "ghost"

// Client is a read-only GitHub GraphQL client.
type Client struct {
	endpoint string
	token    string
	hc       *http.Client
}

// NewClient returns a Client. endpoint is normally
// "https://api.github.com/graphql"; hc may be nil.
func NewClient(endpoint, token string, hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second}
	}
	return &Client{endpoint: endpoint, token: token, hc: hc}
}

type gqlError struct {
	Message string `json:"message"`
}

type gqlResponse struct {
	Data   json.RawMessage `json:"data"`
	Errors []gqlError      `json:"errors"`
}

func (c *Client) do(ctx context.Context, query string, vars map[string]any, out any) error {
	body, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	if err != nil {
		return fmt.Errorf("encoding request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("building request: %w", err)
	}
	req.Header.Set("Authorization", "bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("calling GitHub: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return fmt.Errorf("reading GitHub response: %w", err)
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return errors.New("GitHub authentication failed (HTTP 401): check GH_TOKEN, GITHUB_TOKEN or `gh auth login`")
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GitHub returned HTTP %d", resp.StatusCode)
	}
	var r gqlResponse
	if err := json.Unmarshal(raw, &r); err != nil {
		return fmt.Errorf("decoding GitHub response: %w", err)
	}
	if len(r.Errors) > 0 {
		msgs := make([]string, len(r.Errors))
		for i, e := range r.Errors {
			msgs[i] = e.Message
		}
		return fmt.Errorf("GitHub GraphQL error: %s", strings.Join(msgs, "; "))
	}
	if err := json.Unmarshal(r.Data, out); err != nil {
		return fmt.Errorf("decoding GitHub data: %w", err)
	}
	return nil
}

// Viewer returns the login of the token's user.
func (c *Client) Viewer(ctx context.Context) (string, error) {
	var d struct {
		Viewer struct {
			Login string `json:"login"`
		} `json:"viewer"`
	}
	if err := c.do(ctx, viewerQuery, nil, &d); err != nil {
		return "", fmt.Errorf("fetching viewer: %w", err)
	}
	return d.Viewer.Login, nil
}

type login struct {
	Login    string `json:"login"`
	Typename string `json:"__typename"`
}

type oidNode struct {
	Commit struct {
		Oid string `json:"oid"`
	} `json:"commit"`
}

// contextNode is a CheckRun or StatusContext from statusCheckRollup.
type contextNode struct {
	Typename   string     `json:"__typename"`
	Name       string     `json:"name"`
	Status     string     `json:"status"`
	Conclusion string     `json:"conclusion"`
	StartedAt  *time.Time `json:"startedAt"`
	CheckSuite *struct {
		WorkflowRun *struct {
			Workflow *struct {
				Name string `json:"name"`
			} `json:"workflow"`
		} `json:"workflowRun"`
	} `json:"checkSuite"`
	Context string `json:"context"`
	State   string `json:"state"`
}

type checkKey struct{ workflow, name string }

// runKey identifies a CheckRun across re-runs.
func (k contextNode) runKey() checkKey {
	key := checkKey{name: k.Name}
	if cs := k.CheckSuite; cs != nil && cs.WorkflowRun != nil && cs.WorkflowRun.Workflow != nil {
		key.workflow = cs.WorkflowRun.Workflow.Name
	}
	return key
}

type prNode struct {
	Number         int       `json:"number"`
	Title          string    `json:"title"`
	URL            string    `json:"url"`
	CreatedAt      time.Time `json:"createdAt"`
	IsDraft        bool      `json:"isDraft"`
	Additions      int       `json:"additions"`
	Deletions      int       `json:"deletions"`
	ReviewDecision *string   `json:"reviewDecision"`
	HeadRefOid     string    `json:"headRefOid"`
	Author         *login    `json:"author"`
	Commits        struct {
		Nodes []oidNode `json:"nodes"`
	} `json:"commits"`
	Reviews struct {
		Nodes []struct {
			Author      *login    `json:"author"`
			State       string    `json:"state"`
			Body        string    `json:"body"`
			URL         string    `json:"url"`
			SubmittedAt time.Time `json:"submittedAt"`
			Commit      *struct {
				Oid string `json:"oid"`
			} `json:"commit"`
		} `json:"nodes"`
	} `json:"reviews"`
	LastCommit struct {
		Nodes []struct {
			Commit struct {
				StatusCheckRollup *struct {
					Contexts struct {
						Nodes []contextNode `json:"nodes"`
					} `json:"contexts"`
				} `json:"statusCheckRollup"`
			} `json:"commit"`
		} `json:"nodes"`
	} `json:"lastCommit"`
}

type prPage struct {
	Repository *struct {
		PullRequests struct {
			PageInfo struct {
				HasNextPage bool   `json:"hasNextPage"`
				EndCursor   string `json:"endCursor"`
			} `json:"pageInfo"`
			Nodes []prNode `json:"nodes"`
		} `json:"pullRequests"`
	} `json:"repository"`
}

// FetchOpenPRs returns every open PR in repo, oldest first.
func (c *Client) FetchOpenPRs(ctx context.Context, repo config.Repo) ([]PR, error) {
	var prs []PR
	var cursor *string
	for {
		vars := map[string]any{"owner": repo.Owner, "name": repo.Name, "cursor": cursor}
		var d prPage
		if err := c.do(ctx, pullRequestsQuery, vars, &d); err != nil {
			return nil, fmt.Errorf("fetching open PRs for %s: %w", repo, err)
		}
		if d.Repository == nil {
			return nil, fmt.Errorf("fetching open PRs for %s: repository not found", repo)
		}
		conn := d.Repository.PullRequests
		for _, n := range conn.Nodes {
			prs = append(prs, convertPR(repo.String(), n))
		}
		if !conn.PageInfo.HasNextPage {
			return prs, nil
		}
		next := conn.PageInfo.EndCursor
		cursor = &next
	}
}

func authorOrGhost(l *login) string {
	if l == nil || l.Login == "" {
		return ghost
	}
	return l.Login
}

func convertPR(repo string, n prNode) PR {
	pr := PR{
		Repo: repo, Number: n.Number, Title: n.Title, URL: n.URL,
		Author: authorOrGhost(n.Author), CreatedAt: n.CreatedAt, IsDraft: n.IsDraft,
		Additions: n.Additions, Deletions: n.Deletions, HeadSHA: n.HeadRefOid,
	}
	if n.ReviewDecision != nil {
		pr.ReviewDecision = *n.ReviewDecision
	}
	for _, cn := range n.Commits.Nodes {
		pr.CommitSHAs = append(pr.CommitSHAs, cn.Commit.Oid)
	}
	for _, r := range n.Reviews.Nodes {
		if r.State == "PENDING" {
			continue
		}
		rv := Review{
			Author: authorOrGhost(r.Author), IsBot: r.Author != nil && r.Author.Typename == "Bot",
			State: r.State, Body: r.Body, URL: r.URL, SubmittedAt: r.SubmittedAt,
		}
		if r.Commit != nil {
			rv.CommitSHA = r.Commit.Oid
		}
		pr.Reviews = append(pr.Reviews, rv)
	}
	for _, lc := range n.LastCommit.Nodes {
		if lc.Commit.StatusCheckRollup == nil {
			continue
		}
		pr.Checks = append(pr.Checks, convertContexts(lc.Commit.StatusCheckRollup.Contexts.Nodes)...)
	}
	return pr
}

// convertContexts maps rollup contexts to Checks. A re-run adds a new CheckRun
// with the same name and workflow, so only the newest run per (workflow, name)
// is kept: a null startedAt is oldest, and on a tie the later one in list
// order wins. Survivors keep list order.
func convertContexts(nodes []contextNode) []Check {
	type run struct {
		at  time.Time
		idx int
	}
	newest := map[checkKey]run{}
	for i, k := range nodes {
		if k.Typename != "CheckRun" {
			continue
		}
		key := k.runKey()
		var at time.Time
		if k.StartedAt != nil {
			at = *k.StartedAt
		}
		if prev, ok := newest[key]; ok && at.Before(prev.at) {
			continue
		}
		newest[key] = run{at: at, idx: i}
	}
	var out []Check
	for i, k := range nodes {
		switch k.Typename {
		case "CheckRun":
			key := k.runKey()
			if newest[key].idx != i {
				continue
			}
			out = append(out, Check{Name: k.Name, State: checkRunState(k.Status, k.Conclusion)})
		case "StatusContext":
			out = append(out, Check{Name: k.Context, State: statusState(k.State)})
		}
	}
	return out
}

func checkRunState(status, conclusion string) CheckState {
	if status != "COMPLETED" {
		return CheckPending
	}
	switch conclusion {
	case "SUCCESS":
		return CheckPass
	case "NEUTRAL", "SKIPPED":
		return CheckNeutral
	default:
		return CheckFail
	}
}

func statusState(state string) CheckState {
	switch state {
	case "SUCCESS":
		return CheckPass
	case "PENDING", "EXPECTED":
		return CheckPending
	default:
		return CheckFail
	}
}
