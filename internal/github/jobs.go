package github

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/meschoening/silkpool/internal/secret"
)

// A QueuedJob is a job GitHub holds queued in a target, waiting for a
// runner that carries every one of its labels. What GitHub says of it,
// its names and labels, is scrubbed (package secret) as it's copied in,
// since whoever wrote the workflow wrote them.
type QueuedJob struct {
	// Repository is owner/name, where its workflow runs.
	Repository string
	// Run is its workflow run's ID, RunAttempt the run's attempt, and
	// Workflow the workflow's name.
	Run        int64
	RunAttempt int
	Workflow   string
	// ID is the job's ID, and Name its name.
	ID   int64
	Name string
	// Labels are its runs-on labels, as GitHub lists them.
	Labels []string
	// Queued is when GitHub queued it.
	Queued time.Time
	// URL is its page on GitHub.
	URL string
}

// workflowRun and workflowJob are a run and a job as GitHub's JSON has
// them.
type workflowRun struct {
	ID int64 `json:"id"`
}

type workflowJob struct {
	ID           int64     `json:"id"`
	RunID        int64     `json:"run_id"`
	RunAttempt   int       `json:"run_attempt"`
	Name         string    `json:"name"`
	WorkflowName string    `json:"workflow_name"`
	Status       string    `json:"status"`
	RunnerID     int64     `json:"runner_id"`
	Labels       []string  `json:"labels"`
	CreatedAt    time.Time `json:"created_at"`
	HTMLURL      string    `json:"html_url"`
}

// runStatuses are the statuses of the runs whose jobs QueuedJobs reads:
// a run is queued while none of its jobs has started, and in progress
// once one has, while another may still wait.
var runStatuses = []string{"queued", "in_progress"}

// QueuedJobs lists the jobs GitHub holds queued in t, oldest first: in
// a repository target, its repository's; in an organization target, those
// of each repository the installation covers that t's runner group
// serves, and never a public one's. Each repository costs a call for its
// queued runs, one for its runs in progress, and one for each such run's
// jobs; an organization target costs its runner group's reads and the
// installation's repositories on top. Counting counts them.
func (c *Client) QueuedJobs(ctx context.Context, t Target) ([]QueuedJob, error) {
	repos := []Repository{{Owner: t.Owner, Name: t.Repo}}
	if t.IsOrganization() {
		var err error
		if repos, err = c.servedRepos(ctx, t); err != nil {
			return nil, err
		}
	}
	out := []QueuedJob{}
	for _, r := range repos {
		jobs, err := c.queuedIn(ctx, t, r)
		if err != nil {
			return nil, err
		}
		out = append(out, jobs...)
	}
	slices.SortStableFunc(out, func(a, b QueuedJob) int {
		if c := a.Queued.Compare(b.Queued); c != 0 {
			return c
		}
		return int(a.ID - b.ID)
	})
	return out, nil
}

// servedRepos returns the private repositories of the installation that t's
// runner group serves.
func (c *Client) servedRepos(ctx context.Context, t Target) ([]Repository, error) {
	g, err := c.Group(ctx, t)
	if err != nil {
		return nil, err
	}
	installed, err := c.Repositories(ctx)
	if err != nil {
		return nil, err
	}
	out := []Repository{}
	for _, r := range installed {
		if !r.Private || !strings.EqualFold(r.Owner, t.Owner) {
			continue
		}
		if g.Visibility == "selected" && !slices.ContainsFunc(g.Repositories, func(s Repository) bool { return s.ID == r.ID }) {
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

// queuedIn lists the queued jobs of repository r, through a token for t.
func (c *Client) queuedIn(ctx context.Context, t Target, r Repository) ([]QueuedJob, error) {
	jobs, err := c.jobsIn(ctx, t, r, runStatuses)
	if err != nil {
		return nil, err
	}
	out := []QueuedJob{}
	for _, j := range jobs {
		if j.Status != "queued" {
			continue
		}
		labels := []string{}
		for _, l := range j.Labels {
			labels = append(labels, secret.Scrub(l))
		}
		out = append(out, QueuedJob{
			Repository: r.FullName(), Run: j.RunID, RunAttempt: j.RunAttempt, Workflow: secret.Scrub(j.WorkflowName),
			ID: j.ID, Name: secret.Scrub(j.Name), Labels: labels, Queued: j.CreatedAt.UTC(), URL: secret.Scrub(j.HTMLURL),
		})
	}
	return out, nil
}

// jobsIn lists the latest attempt's jobs of each of repository r's runs
// whose status is one of statuses, through a token for t. Each status
// costs a call, and each run another.
func (c *Client) jobsIn(ctx context.Context, t Target, r Repository, statuses []string) ([]workflowJob, error) {
	// An organization target's token reaches every repository of the
	// installation, so one token serves them all.
	s := t.scope()
	base := runsPath(r.Owner, r.Name)
	var runs []int64
	for _, status := range statuses {
		got, err := list[workflowRun](ctx, c, s, base+"?status="+status+"&per_page=100", "workflow_runs")
		if err != nil {
			return nil, err
		}
		for _, run := range got {
			if !slices.Contains(runs, run.ID) {
				runs = append(runs, run.ID)
			}
		}
	}
	var out []workflowJob
	for _, run := range runs {
		jobs, err := list[workflowJob](ctx, c, s, fmt.Sprintf("%s/%d/jobs?filter=latest&per_page=100", base, run), "jobs")
		if err != nil {
			if Status(err) == http.StatusNotFound {
				// The run was deleted between the two reads.
				continue
			}
			return nil, err
		}
		out = append(out, jobs...)
	}
	return out, nil
}

// runsPath is the path of the workflow runs of repository owner/name.
func runsPath(owner, name string) string {
	return "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(name) + "/actions/runs"
}

// countKey is the context key of a count of the requests a client sends.
type countKey struct{}

// Counting returns ctx with a count of the requests every client sends
// with it, and a function that reads the count. A request the client
// holds back, as while a rate limit is spent, isn't sent, so it isn't
// counted.
func Counting(ctx context.Context) (context.Context, func() int) {
	n := new(atomic.Int64)
	return context.WithValue(ctx, countKey{}, n), func() int { return int(n.Load()) }
}

// count counts one request sent with ctx, if ctx is counting.
func count(ctx context.Context) {
	if n, ok := ctx.Value(countKey{}).(*atomic.Int64); ok {
		n.Add(1)
	}
}
