package diagnose

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/SwaroopShenoy/LogVoyant/internal/kube"
)

func TestRun(t *testing.T) {
	var pod kube.Pod
	err := json.Unmarshal([]byte(`{"metadata":{"name":"api-1"},"spec":{"containers":[{"name":"app"}]},
		"status":{"containerStatuses":[{"name":"app","restartCount":4,
		"state":{"waiting":{"reason":"CrashLoopBackOff"}},"lastState":{"terminated":{"reason":"OOMKilled","exitCode":137}}}]}}`), &pod)
	if err != nil {
		t.Fatal(err)
	}
	got := Run(Input{Pods: []kube.Pod{pod}, Lines: []kube.Line{
		{Level: "ERROR", Text: "dial tcp 10.0.0.1:5432: connection refused"},
		{Level: "ERROR", Text: "dial tcp 10.0.0.2:5432: connection refused"},
		{Level: "INFO", Text: "out of memory is only mentioned here"},
	}})
	var titles []string
	for _, f := range got {
		titles = append(titles, f.Title)
	}
	joined := strings.Join(titles, "|")
	for _, want := range []string{"Container OOMKilled", "Crash loop", "Connection refused", "Most frequent errors"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in %s", want, joined)
		}
	}
	if strings.Contains(joined, "Out of memory") {
		t.Error("INFO lines must not produce findings")
	}
	if got[0].Severity != "P0" {
		t.Errorf("not sorted by severity: %s", got[0].Severity)
	}
}

func TestRedact(t *testing.T) {
	in := `password=hunter2 Authorization: Bearer abcdefgh12345 postgres://u:s3cret@db/x AKIAABCDEFGHIJKLMNOP "api_key": "zzz999"`
	out := Redact(in)
	for _, secret := range []string{"hunter2", "abcdefgh12345", "s3cret", "AKIAABCDEFGHIJKLMNOP", "zzz999"} {
		if strings.Contains(out, secret) {
			t.Errorf("%q survived: %s", secret, out)
		}
	}
}
