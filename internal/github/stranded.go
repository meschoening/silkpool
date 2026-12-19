package github

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/meschoening/silkpool/internal/node"
	"github.com/meschoening/silkpool/internal/registration"
	"github.com/meschoening/silkpool/internal/secret"
)

// The backstop for a stranded job (ADR 0024): the Hub finds the job
// GitHub still shows in progress on a runner its node no longer hosts,
// and cancels its run. Only the cancel's token asks for Actions: write,
// so an App that hasn't accepted the permission keeps working for
// everything else.

// inProgress is the status of the runs whose jobs FindJob reads: a run
// with a job in progress is in progress.
var inProgress = []string{"in_progress"}

// FindJob carries out a FindJob effect: it looks for the job GitHub
// shows in progress on runner id in t, reading the runs in progress and
// their jobs as QueuedJobs does: in a repository target, its
// repository's; in an organization target, those of each repository the
// installation covers that t's runner group serves, and never a public
// one's. The job's runner ID must be id: a runner of the same name
// elsewhere isn't it, and a queued job never is. It returns, for runner
// name:
//
//   - JobFound, with the job's run, whose repository is scrubbed as it's
//     copied in, for showing, the repository as GitHub names it, for
//     the cancel's requests, and the job's ID;
//   - JobNotFound when no job in progress is on id;
//   - FindFailed for a call that failed, with its status: 429 for any
//     rate limit, 0 with no answer.
func (c *Client) FindJob(ctx context.Context, t Target, name string, id int64) registration.Event {
	repos := []Repository{{Owner: t.Owner, Name: t.Repo}}
	if t.IsOrganization() {
		var err error
		if repos, err = c.servedRepos(ctx, t); err != nil {
			return registration.FindFailed{Runner: name, Status: Status(err)}
		}
	}
	for _, r := range repos {
		jobs, err := c.jobsIn(ctx, t, r, inProgress)
		if err != nil {
			status := Status(err)
			if t.unreachable(err) {
				status = http.StatusNotFound
			}
			return registration.FindFailed{Runner: name, Status: status}
		}
		for _, j := range jobs {
			if j.Status == "in_progress" && j.RunnerID == id {
				run := node.Run{Repository: secret.Scrub(r.FullName()), ID: j.RunID}
				return registration.JobFound{Runner: name, Run: run, Repository: r.FullName(), Job: j.ID}
			}
		}
	}
	return registration.JobNotFound{Runner: name}
}

// Cancel carries out a CancelRun effect: it reads job afresh, and if
// GitHub still shows it in progress on runner id, cancels run with a
// plain cancel (never a force-cancel), which cancels every job of the
// run. Every request names the run's repository as repository, which is
// owner/name as GitHub names it, never scrubbed. Its token alone asks
// for Actions: write, narrowed to that repository. It returns the result
// as CancelAnswered for runner name: Ended when the fresh read found the
// job gone, completed or on another runner, so nothing was cancelled;
// otherwise the cancel's status, 202 when GitHub accepted it, 409 when
// the run had already completed, and 403 when the App lacks Actions:
// write, whether GitHub refused the cancel's token for its permissions
// (422) or the cancel. A token
// refused for another reason, such as the repository leaving the
// installation, and a failed read, read as 429 for any rate limit and 0
// otherwise: neither is the cancel's answer, so both are tried again.
func (c *Client) Cancel(ctx context.Context, t Target, name string, id int64, repository string, run, job int64) registration.CancelAnswered {
	answer := registration.CancelAnswered{Runner: name}
	owner, repo, ok := strings.Cut(repository, "/")
	if !ok {
		answer.Status = http.StatusNotFound
		return answer
	}
	// The cancel's token comes first, so the POST follows the fresh read
	// at once, and an App without Actions: write reads nothing more.
	if _, _, err := c.tokenFor(ctx, cancelScope(repo)); err != nil {
		answer.Status = cancelStatus(err)
		return answer
	}
	var j workflowJob
	path := fmt.Sprintf("/repos/%s/%s/actions/jobs/%d", url.PathEscape(owner), url.PathEscape(repo), job)
	if _, err := c.do(ctx, t.scope(), http.MethodGet, path, nil, &j); err != nil {
		if Status(err) == http.StatusNotFound {
			if _, token := tokenFailed(err); !token {
				// The job, or its run, is gone.
				answer.Ended = true
				return answer
			}
		}
		if answer.Status = Status(err); answer.Status != http.StatusTooManyRequests {
			answer.Status = 0
		}
		return answer
	}
	if j.Status != "in_progress" || j.RunnerID != id || j.RunID != run {
		answer.Ended = true
		return answer
	}
	cancel := fmt.Sprintf("%s/%d/cancel", runsPath(owner, repo), run)
	if _, err := c.do(ctx, cancelScope(repo), http.MethodPost, cancel, nil, nil); err != nil {
		answer.Status = cancelStatus(err)
		return answer
	}
	answer.Status = http.StatusAccepted
	return answer
}

// cancelStatus is the status a failed cancel reads as: 403 for a token
// GitHub refused because the installation doesn't hold Actions: write;
// for a token refused otherwise, as for a suspended installation or a
// repository it no longer covers, 429 for a rate limit and 0 otherwise,
// tried again; and GitHub's own answer to the cancel.
func cancelStatus(err error) int {
	e, token := tokenFailed(err)
	switch {
	case !token:
		return Status(err)
	case e.Status == http.StatusUnprocessableEntity && strings.Contains(e.Message, "permissions requested are not granted"):
		return http.StatusForbidden
	case e.Status == http.StatusTooManyRequests:
		return e.Status
	}
	return 0
}

// cancelScope is the scope of the cancel's token: narrowed to the run's
// repository, named repo, with Actions: write and nothing else but the
// metadata every token carries. No other token asks for Actions: write.
func cancelScope(repo string) scope {
	return scope{repos: []string{repo}, perms: map[string]string{"actions": "write", "metadata": "read"}}
}
