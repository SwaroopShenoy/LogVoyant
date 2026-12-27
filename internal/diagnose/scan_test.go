package diagnose

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/SwaroopShenoy/LogVoyant/internal/kube"
)

func decode[T any](t *testing.T, s string) (v T) {
	t.Helper()
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestScanFindsProblemsWithoutLogs(t *testing.T) {
	web := Workload{Kind: "Deployment", Workload: decode[kube.Workload](t, `{"metadata":{"name":"web","namespace":"shop"},
		"spec":{"replicas":2,"selector":{"matchLabels":{"app":"web"}}}}`)}
	event := func(kind, name, reason string) kube.Event {
		return decode[kube.Event](t, fmt.Sprintf(`{"metadata":{"namespace":"shop"},"type":"Warning","reason":%q,
			"message":"m","involvedObject":{"kind":%q,"name":%q}}`, reason, kind, name))
	}
	got := Scan(ScanInput{
		Workloads: []Workload{web},
		Pods: []kube.Pod{
			decode[kube.Pod](t, `{"metadata":{"uid":"1","name":"web-abc-1","namespace":"shop","labels":{"app":"web"}},
				"status":{"phase":"Pending","conditions":[{"type":"PodScheduled","status":"False","reason":"Unschedulable","message":"0/3 nodes"}]}}`),
			decode[kube.Pod](t, `{"metadata":{"uid":"2","name":"lone","namespace":"shop"},"status":{"phase":"Failed","reason":"Evicted","message":"low on memory"}}`),
		},
		Events: []kube.Event{event("ReplicaSet", "web-abc", "FailedCreate"), event("Pod", "web-abc-1", "FailedMount"),
			event("Service", "web", "Whatever"), event("Pod", "deleted-pod", "Unhealthy")},
		Nodes:  []kube.Node{decode[kube.Node](t, `{"metadata":{"name":"n1"},"status":{"conditions":[{"type":"Ready","status":"False"}]}}`)},
		Claims: []kube.Claim{decode[kube.Claim](t, `{"metadata":{"name":"data","namespace":"shop"},"status":{"phase":"Pending"}}`)},
	})
	titles := map[string]bool{}
	for _, p := range got {
		for _, f := range p.Findings {
			titles[p.Kind+"/"+p.Name+": "+f.Title] = true
		}
	}
	for _, want := range []string{
		"Deployment/web: Pods cannot be created", "Deployment/web: Volume cannot be mounted",
		"Deployment/web: Pod cannot be scheduled", "Pod/lone: Pod evicted", "Node/n1: Node not ready",
		"PersistentVolumeClaim/data: Volume claim pending", "Service/web: Warning event: Whatever",
	} {
		if !titles[want] {
			t.Errorf("missing %q in %v", want, titles)
		}
	}
	if len(got) != 5 || got[0].Kind != "Node" {
		t.Errorf("want 5 problems, worst first: %+v", got)
	}
}

func TestOldOOMKillIsNotAnOutage(t *testing.T) {
	pod := func(finished time.Time, state string) kube.Pod {
		return decode[kube.Pod](t, fmt.Sprintf(`{"metadata":{"name":"p"},"spec":{"containers":[{"name":"a"}]},
			"status":{"containerStatuses":[{"name":"a","restartCount":1,%q:{"terminated":{"reason":"OOMKilled","exitCode":137,"finishedAt":%q}},
			"state":{"running":{}}}]}}`, state, finished.Format(time.RFC3339)))
	}
	if got := Run(Input{Pods: []kube.Pod{pod(time.Now(), "lastState")}}); got[0].Severity != "P0" {
		t.Errorf("recent: %+v", got)
	}
	if got := Run(Input{Pods: []kube.Pod{pod(time.Now().Add(-72*time.Hour), "lastState")}}); got[0].Severity != "P3" {
		t.Errorf("old: %+v", got)
	}
}

func TestRecoveredThingsAreNotProblems(t *testing.T) {
	event := func(kind, name, reason string) kube.Event {
		return decode[kube.Event](t, fmt.Sprintf(`{"metadata":{"namespace":"shop"},"type":"Warning","reason":%q,
			"involvedObject":{"kind":%q,"name":%q},"lastTimestamp":%q}`, reason, kind, name,
			time.Now().Add(-50*time.Minute).Format(time.RFC3339)))
	}
	healthy := decode[kube.Pod](t, `{"metadata":{"uid":"1","name":"web-abc-1","namespace":"shop","labels":{"app":"web"}},
		"spec":{"nodeName":"n1"},"status":{"phase":"Running","containerStatuses":[{"name":"a","ready":true,"state":{"running":{}}}]}}`)
	failed := decode[kube.Pod](t, `{"metadata":{"uid":"2","name":"migrate-1","namespace":"shop","labels":{"job":"m"}},
		"status":{"phase":"Failed","containerStatuses":[{"name":"a","state":{"terminated":{"exitCode":1}}}]}}`)
	got := Scan(ScanInput{
		Workloads: []Workload{
			{Kind: "Deployment", Workload: decode[kube.Workload](t, `{"metadata":{"name":"web","namespace":"shop"},
				"spec":{"replicas":1,"selector":{"matchLabels":{"app":"web"}}},"status":{"readyReplicas":1}}`)},
			{Kind: "Job", Workload: decode[kube.Workload](t, `{"metadata":{"name":"migrate","namespace":"shop"},
				"spec":{"selector":{"matchLabels":{"job":"m"}}},"status":{"succeeded":1,"conditions":[{"type":"Complete","status":"True"}]}}`)},
		},
		Pods: []kube.Pod{healthy, failed},
		Events: []kube.Event{event("Pod", "web-abc-1", "FailedScheduling"), event("Pod", "web-abc-1", "FailedMount"),
			event("Pod", "web-abc-1", "Unhealthy"), event("ReplicaSet", "web-abc", "FailedCreate")},
	})
	if len(got) != 0 {
		t.Errorf("%+v", got)
	}
}

// Which warnings still count: what must be listed and what must not.
func TestWhichWarningsCount(t *testing.T) {
	ago := func(d time.Duration) string { return time.Now().Add(-d).Format(time.RFC3339) }
	pod := func(age time.Duration, ready bool) kube.Pod {
		return decode[kube.Pod](t, fmt.Sprintf(`{"metadata":{"name":"p","creationTimestamp":%q},"spec":{"nodeName":"n"},
			"status":{"phase":"Running","containerStatuses":[{"name":"a","ready":%v,"state":{"running":{}}}]}}`, ago(age), ready))
	}
	event := func(kind, reason string, last time.Duration, count int) kube.Event {
		return decode[kube.Event](t, fmt.Sprintf(`{"type":"Warning","reason":%q,"count":%d,"lastTimestamp":%q,
			"involvedObject":{"kind":%q,"name":"p"}}`, reason, count, ago(last), kind))
	}
	evicted := decode[kube.Pod](t, `{"metadata":{"name":"old"},"status":{"phase":"Failed","reason":"Evicted"}}`)

	for name, c := range map[string]struct {
		in     Input
		listed bool
	}{
		"flapping probe on a ready pod": {Input{Pods: []kube.Pod{pod(time.Hour, true)}, Events: []kube.Event{event("Pod", "Unhealthy", 5*time.Second, 400)}}, true},
		"young pod that keeps failing":  {Input{Pods: []kube.Pod{pod(2*time.Minute, true)}, Events: []kube.Event{event("Pod", "Unhealthy", time.Second, 40)}}, true},
		"probe failures at startup":     {Input{Pods: []kube.Pod{pod(2*time.Minute, true)}, Events: []kube.Event{event("Pod", "Unhealthy", time.Minute, 3)}}, false},
		"old probe warning":             {Input{Pods: []kube.Pod{pod(time.Hour, true)}, Events: []kube.Event{event("Pod", "Unhealthy", 20*time.Minute, 400)}}, false},
		"old warning, pod not ready":    {Input{Pods: []kube.Pod{pod(time.Hour, false)}, Events: []kube.Event{event("Pod", "Unhealthy", 20*time.Minute, 4)}}, true},
		"evicted pod left behind":       {Input{Ready: true, Pods: []kube.Pod{evicted}}, false},
		"evicted pod, not replaced":     {Input{Unready: true, Pods: []kube.Pod{evicted}}, true},
		"old autoscaler warning":        {Input{Events: []kube.Event{event("HorizontalPodAutoscaler", "FailedGetScale", 20*time.Minute, 9)}}, false},
		"current autoscaler warning":    {Input{Events: []kube.Event{event("HorizontalPodAutoscaler", "FailedGetScale", time.Minute, 9)}}, true},
		"completed job, earlier refusal": {Input{Conditions: []kube.Condition{{Type: "Complete", Status: "True"}},
			Events: []kube.Event{event("Job", "FailedCreate", time.Minute, 1)}}, false},
	} {
		if got := Run(c.in); (len(got) > 0) != c.listed {
			t.Errorf("%s: listed=%v, got %+v", name, c.listed, got)
		}
		if got := Prompt("t", c.in); strings.Contains(got, "- Warning ") != (c.listed && len(c.in.Events) > 0) {
			t.Errorf("%s: warnings in prompt:\n%s", name, got)
		}
	}
}
