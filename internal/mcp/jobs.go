package mcp

// Long tools (a semantic model or a whole report takes minutes to read) run as
// background jobs. An MCP client gives up on a tool call after its own timeout,
// which this server cannot change, and the server must stay responsive meanwhile.
// So a long tool waits for its result only for a while (jobWait, sending progress
// notifications when the client asked for them); if the job is not done by then
// the call returns a job id and says so, and the AI collects the result with
// powerbi_job, which waits again.
//
// Every browser tab a job drives is leased to the job (see browser/lease.go), and the
// tabs it opens go in a window of its own, so jobs and the session's own calls do not
// interfere. At most MaxJobs jobs run at the same time (slots shared by every edgeai
// process of the user, so several MCP sessions together cannot flood the browser with
// tabs and memory); the rest wait in a queue, for at most QueueTimeout. Asking again
// for a job that is already queued or running (same tool, same arguments) attaches to
// it instead of starting a second one.

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"edgeai/internal/browser"
)

// jobWait is how long one call waits for a job: well under the usual 60 s client timeout.
const jobWait = 50 * time.Second

// MaxJobs and QueueTimeout are set from --jobs and --job-queue-timeout; 0 means "use
// EDGE_JOBS / EDGE_JOB_QUEUE_TIMEOUT, else the default".
var (
	MaxJobs      int
	QueueTimeout time.Duration
)

const (
	defaultJobs         = 2
	defaultQueueTimeout = 10 * time.Minute
)

func maxJobs() int {
	if MaxJobs > 0 {
		return MaxJobs
	}
	if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv("EDGE_JOBS"))); err == nil && n > 0 {
		return n
	}
	return defaultJobs
}

func queueTimeout() time.Duration {
	if QueueTimeout > 0 {
		return QueueTimeout
	}
	if d, err := time.ParseDuration(strings.TrimSpace(os.Getenv("EDGE_JOB_QUEUE_TIMEOUT"))); err == nil && d > 0 {
		return d
	}
	return defaultQueueTimeout
}

type job struct {
	id      string
	tool    string
	key     string // tool and arguments: the same request asked twice is one job
	owner   string // the owner name its browser requests carry
	created time.Time

	mu      sync.Mutex
	started time.Time // when it left the queue; zero while queued
	done    chan struct{}
	res     any
	err     error
}

func (j *job) finished() bool {
	select {
	case <-j.done:
		return true
	default:
		return false
	}
}

func (j *job) running() (bool, time.Time) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return !j.started.IsZero(), j.started
}

type jobList struct {
	mu   sync.Mutex
	seq  int
	jobs map[string]*job
	last *job
}

func newJobList() *jobList { return &jobList{jobs: map[string]*job{}} }

// jobKey is the identity of a request: the tool and its arguments.
func jobKey(tool string, a args) string {
	b, _ := json.Marshal(a) // map keys are sorted: equal arguments give equal keys
	return tool + " " + string(b)
}

// start queues fn to run in the background and returns the job. If the same request is
// already queued or running, that job is returned and attached is true. session is the
// MCP session's owner name; the job's own owner is session + "/" + id, passed to fn.
func (l *jobList) start(tool, key, session string, fn func(owner string) (any, error)) (j *job, attached bool) {
	l.mu.Lock()
	for _, old := range l.jobs {
		if old.key == key && !old.finished() {
			l.mu.Unlock()
			return old, true
		}
	}
	l.seq++
	id := fmt.Sprintf("j%d", l.seq)
	j = &job{id: id, tool: tool, key: key, owner: session + "/" + id, created: time.Now(), done: make(chan struct{})}
	l.jobs[id] = j
	l.last = j
	for oid, old := range l.jobs { // keep only the last few finished results
		if len(l.jobs) <= 10 {
			break
		}
		if old.finished() && oid != id {
			delete(l.jobs, oid)
		}
	}
	l.mu.Unlock()

	go func() {
		defer close(j.done)
		defer func() {
			if r := recover(); r != nil {
				j.err = fmt.Errorf("%s crashed: %v", tool, r)
			}
		}()
		release, err := waitForSlot(j)
		if err != nil {
			j.err = err
			return
		}
		defer release()
		j.mu.Lock()
		j.started = time.Now()
		j.mu.Unlock()
		j.res, j.err = fn(j.owner)
	}()
	return j, false
}

// waitForSlot queues the job for one of the concurrent-job slots, for at most the queue timeout.
func waitForSlot(j *job) (func(), error) {
	limit, wait := maxJobs(), queueTimeout()
	deadline := time.Now().Add(wait)
	for {
		release, ok, busy := browser.TrySlot(limit, j.owner, j.tool)
		if ok {
			return release, nil
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("%s waited %s in the queue and never got a slot: %d job(s) are running (the limit is %d at a time, set with --jobs or EDGE_JOBS; the wait limit with --job-queue-timeout or EDGE_JOB_QUEUE_TIMEOUT). Nothing was started; ask again later",
				j.tool, wait.Round(time.Second), busy, limit)
		}
		time.Sleep(time.Second)
	}
}

// get finds a job by id; an empty id means the latest.
func (l *jobList) get(id string) *job {
	l.mu.Lock()
	defer l.mu.Unlock()
	if id == "" {
		return l.last
	}
	return l.jobs[strings.TrimSpace(id)]
}

// wait blocks until the job is done or d has passed, calling tick (if any) every
// few seconds. It reports whether the job is done.
func (j *job) wait(d time.Duration, tick func(elapsed time.Duration)) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	every := time.NewTicker(5 * time.Second)
	defer every.Stop()
	for {
		select {
		case <-j.done:
			return true
		case <-timer.C:
			return false
		case <-every.C:
			if tick != nil {
				tick(time.Since(j.created))
			}
		}
	}
}

// pending is what a call returns while the job has not finished: it tells the AI plainly
// to keep going, and how.
func (j *job) pending() map[string]any {
	state := ""
	if run, at := j.running(); run {
		state = fmt.Sprintf("running for %s", time.Since(at).Round(time.Second))
	} else {
		state = fmt.Sprintf("waiting in the queue for %s (all %d job slots are in use; it starts when one is free)", time.Since(j.created).Round(time.Second), maxJobs())
	}
	msg := fmt.Sprintf("NOT FINISHED YET: %s is a slow read (a big semantic model or a whole report takes 2 to 8 minutes) and is job %s, %s. "+
		"This is normal, nothing failed. Call powerbi_job with {\"id\": %q} to keep waiting (each call waits up to %d seconds) until it returns the result; "+
		"do not start it again and do not give up. Tell the user it is taking a while.", j.tool, j.id, state, j.id, int(jobWait.Seconds()))
	return map[string]any{"content": []any{map[string]any{"type": "text", "text": msg}}}
}
