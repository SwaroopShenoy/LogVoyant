package diagnose

import (
	"strings"
	"testing"

	"github.com/SwaroopShenoy/LogVoyant/internal/kube"
)

func TestRedactCommonShapes(t *testing.T) {
	for _, in := range []string{
		`{"msg":"body={\"password\":\"LEAK\"}"}`,
		`aws_secret_access_key=LEAK/abc`,
		`Authorization: Token LEAK`,
		`Cookie: session=LEAK`,
		`Set-Cookie: a=1; sid=LEAK; Path=/`,
		`cloning with ghp_LEAK1234567890`,
		`using xoxb-LEAK-1234`,
		`Incorrect key sk-proj-LEAK1234`,
		`DB_PASS=LEAK`,
		`password="hunter LEAK"`,
		`password=ab,LEAK`,
		`login failed for LEAK@example.com`,
		`client_secret => 'LEAK'`,
		`GET /cb?access_token=LEAK&x=1`,
		`{"headers":{"authorization":["Basic LEAK"]}}`,
		`{"set-cookie":["connect.sid=LEAK; Path=/"]}`,
		`{"password":["LEAK"]}`,
		`mysqldump --password LEAK db`,
		`helm --token LEAK`,
		`sk_live_LEAK1234`,
		`npm_LEAK1234`,
		`hf_LEAK1234`,
		`AccountName=x;AccountKey=LEAKabc123==`,
		`https://x.blob.core.windows.net/c?sv=1&sig=LEAK`,
		`https://s3.amazonaws.com/b?X-Amz-Signature=LEAK`,
		`https://hooks.slack.com/services/T000/B000/LEAK`,
		`passphrase=LEAK`,
		`{"name":"DB_PASSWORD","value":"LEAK"}`,
		`{\"name\":\"API_TOKEN\",\"value\":\"LEAK\"}`,
		`user:LEAK@tcp(10.0.0.1:3306)/db`,
		`{"set-cookie":["a=1; Path=/","sid=LEAK; Path=/"]}`,
		`{"password":["a","LEAK"]}`,
		`{"password":{"value":"LEAK"}}`,
		`postgres://u:p@LEAK@h/db`,
		`POSTGRES://u:LEAK@h/db`,
	} {
		if out := Redact(in); strings.Contains(out, "LEAK") {
			t.Errorf("%s -> %s", in, out)
		}
	}
	for _, in := range []string{"dial tcp 10.0.0.1:5432: connection refused", "bypass=true for task-runner-abc"} {
		if out := Redact(in); out != in {
			t.Errorf("masked harmless text: %s", out)
		}
	}
}

// Secrets must not survive by being cut short, grouped or split over lines.
func TestPromptRedactsBeforeShortening(t *testing.T) {
	long := "ERROR " + strings.Repeat("x ", 90) + "key AKIAABCDEFGHIJKLMNOP"
	body := "MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEA"
	got := Prompt("t", Input{Lines: []kube.Line{
		{Level: "ERROR", Text: long}, {Level: "ERROR", Text: long},
		{Level: "UNKNOWN", Text: body}, // the BEGIN line was not fetched
		{Level: "UNKNOWN", Text: "-----END PRIVATE KEY-----"},
	}})
	for _, secret := range []string{"AKIAABCD", body} {
		if strings.Contains(got, secret) {
			t.Errorf("%q survived:\n%s", secret, got)
		}
	}
}

func TestLinesWithoutALevelAreChecked(t *testing.T) {
	line := kube.ParseLine("2026/01/02 03:04:05 dial tcp: connection refused")
	if got := Run(Input{Lines: []kube.Line{line}}); len(got) != 1 || got[0].Title != "Connection refused" {
		t.Errorf("%+v", got)
	}
}

func TestWorkloadWithoutPods(t *testing.T) {
	got := Run(Input{Conditions: []kube.Condition{{Type: "ReplicaFailure", Status: "True", Reason: "FailedCreate", Message: "exceeded quota"}}})
	if len(got) != 1 || got[0].Title != "Pods cannot be created" {
		t.Errorf("%+v", got)
	}
	if got := Run(Input{ScaledDown: true}); len(got) != 1 || got[0].Severity != "P3" {
		t.Errorf("%+v", got)
	}
}

func TestPrefixedKeyOverSeveralLines(t *testing.T) {
	body := "MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEA"
	line := func(text string) kube.Line { return kube.Line{Pod: "p", Container: "c", Text: text} }
	for name, lines := range map[string][]kube.Line{
		"whole key": {line("app | -----BEGIN PRIVATE KEY-----"), line("app | " + body), line("app | tail=="), line("app | -----END PRIVATE KEY-----")},
		"no BEGIN":  {line("app | " + body), line("app | -----END PRIVATE KEY-----")},
	} {
		for _, got := range redactLines(lines) {
			if strings.Contains(got.Text, body) || strings.Contains(got.Text, "tail==") {
				t.Errorf("%s: %s", name, got.Text)
			}
		}
	}
}
