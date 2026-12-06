package errlog

import (
	"strings"
	"testing"
)

func TestRedactRemovesSecretsAndPersonalDetails(t *testing.T) {
	cases := []string{
		"Authorization: " + "Bear" + "er abcdef1234567890abcdef",
		"token=" + "gh" + "p_" + "abcdefghijklmnop1234",
		"clone https://user:" + "hunter2pass" + "@git.example.com/a/b failed",
		"mail me at someone@example.com",
		"password: \"correct horse\"",
		"open /home/alice/.config/x: denied",
		"from 192.168.1.20 refused",
		"key " + "ey" + "JhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abc123def456",
	}
	banned := []string{"abcdef1234567890", "gh" + "p_", "hunter2pass", "someone@", "correct horse", "alice", "192.168", "ey" + "JhbG"}
	for _, in := range cases {
		out := Redact(in)
		for _, b := range banned {
			if strings.Contains(out, b) {
				t.Errorf("Redact(%q) = %q still has %q", in, out, b)
			}
		}
	}
	if got := Redact("agent exited with an error: exit status 143"); got != "agent exited with an error: exit status 143" {
		t.Errorf("an ordinary message was changed: %q", got)
	}
}

func TestFingerprintGroupsSameProblem(t *testing.T) {
	a := Fingerprint(Entry{Source: "agent", Where: "agent claude", Message: "run 1a2b3c4d5e6f failed after 123456 ms"})
	b := Fingerprint(Entry{Source: "agent", Where: "agent claude", Message: "run ffeeddccbbaa failed after 999999 ms"})
	c := Fingerprint(Entry{Source: "agent", Where: "agent claude", Message: "exit status 143"})
	d := Fingerprint(Entry{Source: "agent", Where: "agent claude", Message: "exit status 137"})
	if a != b {
		t.Error("ids and long numbers should not split a group")
	}
	if c == d {
		t.Error("different exit codes are different problems")
	}
}

func TestReportWithoutSinkAndWithPanickingSink(t *testing.T) {
	SetSink(nil)
	Report(Entry{Message: "x"}) // must not panic
	SetSink(func(Entry, string) { panic("boom") })
	defer SetSink(nil)
	Report(Entry{Message: "x"})
}
