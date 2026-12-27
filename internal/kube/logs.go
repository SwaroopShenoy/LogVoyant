package kube

import (
	"bufio"
	"context"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const maxLineBytes = 32 << 10

// Line is one log line.
type Line struct {
	Time      time.Time `json:"ts"`
	Pod       string    `json:"pod"`
	Container string    `json:"container"`
	Level     string    `json:"level"` // FATAL, ERROR, WARN, INFO, DEBUG, UNKNOWN
	Text      string    `json:"text"`
}

// LogOptions selects which part of a container's log to read.
type LogOptions struct {
	Follow    bool
	Previous  bool
	Tail      int
	Since     time.Duration
	SinceTime time.Time
}

// Logs reads a container log, calling emit for each line until the log ends.
func (c *Client) Logs(ctx context.Context, namespace, pod, container string, o LogOptions, emit func(Line)) error {
	q := url.Values{"container": {container}, "timestamps": {"true"}}
	if o.Follow {
		q.Set("follow", "true")
	}
	if o.Previous {
		q.Set("previous", "true")
	}
	if !o.SinceTime.IsZero() {
		q.Set("sinceTime", o.SinceTime.UTC().Format(time.RFC3339))
	} else {
		if o.Tail > 0 {
			q.Set("tailLines", strconv.Itoa(o.Tail))
		}
		if o.Since > 0 {
			q.Set("sinceSeconds", strconv.Itoa(int(o.Since.Seconds())))
		}
	}
	body, err := c.Stream(ctx, Path("/api/v1", namespace, "pods")+"/"+url.PathEscape(pod)+"/log", q)
	if err != nil {
		return err
	}
	defer body.Close()

	r := bufio.NewReaderSize(body, maxLineBytes)
	truncated := false
	for {
		chunk, more, err := r.ReadLine()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err.Error() == "EOF" {
				return nil
			}
			return err
		}
		if !truncated {
			line := ParseLine(string(chunk))
			line.Pod, line.Container = pod, container
			emit(line)
		}
		truncated = more // drop the rest of an oversized line
	}
}

var (
	levelRe = regexp.MustCompile(`\b(FATAL|PANIC|CRITICAL|ERROR|ERR|WARNING|WARN|INFO|DEBUG|TRACE)\b|(?i:\blevel"?\s*[=:]\s*"?(fatal|panic|critical|error|err|warning|warn|info|debug|trace)\b)`)
	klogRe  = regexp.MustCompile(`^([IWEF])\d{4} \d\d:\d\d:\d\d`)
	ansiRe  = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)
)

var levels = map[string]string{
	"FATAL": "FATAL", "PANIC": "FATAL", "CRITICAL": "FATAL",
	"ERROR": "ERROR", "ERR": "ERROR", "WARNING": "WARN", "WARN": "WARN",
	"INFO": "INFO", "DEBUG": "DEBUG", "TRACE": "DEBUG",
	"I": "INFO", "W": "WARN", "E": "ERROR", "F": "FATAL",
}

// ParseLine splits off the timestamp added by the API server and guesses the level.
func ParseLine(s string) Line {
	l := Line{Level: "UNKNOWN"}
	if stamp, rest, ok := strings.Cut(s, " "); ok {
		if t, err := time.Parse(time.RFC3339Nano, stamp); err == nil {
			l.Time, s = t, rest
		}
	}
	l.Text = strings.ToValidUTF8(ansiRe.ReplaceAllString(strings.TrimRight(s, "\r"), ""), "?")
	if m := klogRe.FindStringSubmatch(l.Text); m != nil {
		l.Level = levels[m[1]]
	} else if m := levelRe.FindStringSubmatch(l.Text); m != nil {
		l.Level = levels[strings.ToUpper(m[1]+m[2])]
	} else if strings.HasPrefix(l.Text, "panic:") || strings.HasPrefix(l.Text, "fatal error:") {
		l.Level = "FATAL"
	} else if strings.HasPrefix(l.Text, "Error:") || strings.HasPrefix(l.Text, "error:") || strings.HasPrefix(l.Text, "Traceback ") {
		l.Level = "ERROR"
	}
	return l
}
