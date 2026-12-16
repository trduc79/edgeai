package mcp

import (
	"strings"
	"testing"
	"time"
)

func text(m map[string]any) string {
	c, _ := m["content"].([]any)
	if len(c) == 0 {
		return ""
	}
	return c[0].(map[string]any)["text"].(string)
}

func isolate(t *testing.T) {
	t.Setenv("EDGEAI_STATE_DIR", t.TempDir())
	MaxJobs, QueueTimeout = 0, 0
	t.Cleanup(func() { MaxJobs, QueueTimeout = 0, 0 })
}

func TestJobLifecycle(t *testing.T) {
	isolate(t)
	jl := newJobList()
	release := make(chan struct{})
	key := jobKey("powerbi_model", args{"report": "r"})
	j, attached := jl.start("powerbi_model", key, "s", func(owner string) (any, error) {
		if owner != "s/j1" {
			t.Errorf("owner = %q", owner)
		}
		<-release
		return "the model", nil
	})
	if attached || j.id != "j1" {
		t.Fatalf("start: %v %v", j.id, attached)
	}
	if j.wait(20*time.Millisecond, nil) {
		t.Fatal("job cannot be done yet")
	}
	for i := 0; i < 100; i++ {
		if run, _ := j.running(); run {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	msg := text(j.pending())
	for _, want := range []string{"NOT FINISHED YET", "powerbi_job", `"j1"`, "do not start it again", "running for"} {
		if !strings.Contains(msg, want) {
			t.Errorf("pending message lacks %q: %s", want, msg)
		}
	}
	if again, att := jl.start("powerbi_model", key, "s", nil); !att || again != j {
		t.Error("the same request must attach to the running job")
	}
	close(release)
	if !j.wait(5*time.Second, nil) || j.err != nil || j.res != "the model" {
		t.Fatalf("result: %v %v", j.res, j.err)
	}
	if jl.get("") != j || jl.get("j1") != j || jl.get("nope") != nil {
		t.Error("lookup")
	}
}

func TestJobPanic(t *testing.T) {
	isolate(t)
	jl := newJobList()
	j, _ := jl.start("powerbi_model", "k", "s", func(string) (any, error) { panic("boom") })
	if !j.wait(5*time.Second, nil) || j.err == nil || !strings.Contains(j.err.Error(), "boom") {
		t.Fatalf("panic not turned into an error: %v", j.err)
	}
}

func TestJobQueueLimitAndTimeout(t *testing.T) {
	isolate(t)
	MaxJobs, QueueTimeout = 1, 1500*time.Millisecond
	jl := newJobList()
	hold := make(chan struct{})
	first, _ := jl.start("powerbi_model", "a", "s", func(string) (any, error) { <-hold; return "a", nil })
	for i := 0; i < 100; i++ {
		if run, _ := first.running(); run {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	ran := false
	second, _ := jl.start("powerbi_fields", "b", "s", func(string) (any, error) { ran = true; return "b", nil })
	if run, _ := second.running(); run {
		t.Fatal("second job must wait in the queue")
	}
	if msg := text(second.pending()); !strings.Contains(msg, "queue") {
		t.Errorf("queued message: %s", msg)
	}
	if !second.wait(10*time.Second, nil) || second.err == nil || !strings.Contains(second.err.Error(), "queue") || ran {
		t.Fatalf("queue timeout: err=%v ran=%v", second.err, ran)
	}
	close(hold)
	first.wait(5*time.Second, nil)

	// a free slot lets the next job through
	third, _ := jl.start("powerbi_fields", "c", "s", func(string) (any, error) { return "c", nil })
	if !third.wait(5*time.Second, nil) || third.err != nil {
		t.Fatalf("third: %v", third.err)
	}
}

func TestEnvLimits(t *testing.T) {
	isolate(t)
	t.Setenv("EDGE_JOBS", "5")
	t.Setenv("EDGE_JOB_QUEUE_TIMEOUT", "2m")
	if maxJobs() != 5 || queueTimeout() != 2*time.Minute {
		t.Errorf("env: %d %v", maxJobs(), queueTimeout())
	}
	MaxJobs, QueueTimeout = 3, time.Minute
	if maxJobs() != 3 || queueTimeout() != time.Minute {
		t.Error("flags must win over env")
	}
}
