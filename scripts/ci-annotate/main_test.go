package main

import (
	"fmt"
	"strings"
	"testing"
)

func annotate(log string) []string {
	return render(parse(log), newRedactor(nil))
}

func expect(t *testing.T, log string, want ...string) {
	t.Helper()
	got := annotate(log)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestFailedTests(t *testing.T) {
	expect(t, `ok  	github.com/sipeed/picoclaw/pkg/bus	0.1s
12:00:00 INF some log
--- FAIL: TestPlain (0.00s)
    a_test.go:3: note
    a_test.go:4: want 100%
        got 2
--- FAIL: TestParent (0.00s)
    --- PASS: TestParent/fine (0.00s)
    --- FAIL: TestParent/in_ner (0.00s)
        a_test.go:9: bad sub
FAIL
FAIL	github.com/sipeed/picoclaw/pkg/tools	0.5s
?   	github.com/sipeed/picoclaw/pkg/none	[no test files]
FAIL
`,
		"::error file=pkg/tools/a_test.go,line=4,title=TestPlain::pkg/tools%0Aa_test.go:3: note%0Aa_test.go:4: want 100%25%0Agot 2",
		"::error file=pkg/tools/a_test.go,line=9,title=TestParent/in_ner::pkg/tools%0Aa_test.go:9: bad sub")
}

func TestDataRace(t *testing.T) {
	expect(t, `==================
WARNING: DATA RACE
Write at 0x00c000 by goroutine 9:
  runtime.mapassign()
      /opt/go/src/runtime/map.go:10 +0x1
  github.com/sipeed/picoclaw/pkg/agent.run()
      /home/runner/work/picoclaw/picoclaw/pkg/agent/loop.go:12 +0x44

Previous read at 0x00c000 by goroutine 8:
  github.com/sipeed/picoclaw/pkg/agent.TestLoop()
      /home/runner/work/picoclaw/picoclaw/pkg/agent/loop_test.go:30 +0x44

Goroutine 9 (running) created at:
  github.com/sipeed/picoclaw/pkg/agent.start()
      /home/runner/work/picoclaw/picoclaw/pkg/agent/start.go:1 +0x44
==================
--- FAIL: TestLoop (0.01s)
    testing.go:1712: race detected during execution of test
FAIL
FAIL	github.com/sipeed/picoclaw/pkg/agent	0.5s
`, "::error title=TestLoop::pkg/agent%0Adata race: pkg/agent/loop.go:12 and pkg/agent/loop_test.go:30%0Atesting.go:1712: race detected during execution of test")
}

func TestPanicAndTimeout(t *testing.T) {
	expect(t, `--- FAIL: TestMap (0.00s)
panic: assignment to entry in nil map [recovered, repanicked]

goroutine 11 [running]:
testing.tRunner.func1()
	/opt/go/src/testing/testing.go:2128 +0x329
github.com/sipeed/picoclaw/pkg/a.TestMap(0x2f)
	/home/runner/work/picoclaw/picoclaw/pkg/a/a_test.go:5 +0x3f
FAIL	github.com/sipeed/picoclaw/pkg/a	0.5s
panic: test timed out after 10m0s
	running tests:
		TestSlow (9m0s)

goroutine 18 [running]:
FAIL	github.com/sipeed/picoclaw/pkg/b	600.0s
`,
		"::error title=TestMap::pkg/a%0Apanic: assignment to entry in nil map [recovered, repanicked]%0Aat pkg/a/a_test.go:5",
		"::error title=pkg/b::pkg/b%0Apanic: test timed out after 10m0s%0Arunning tests:%0ATestSlow (9m0s)")
}

func TestBuildFailureAndSilentExit(t *testing.T) {
	expect(t, "# github.com/sipeed/picoclaw/pkg/a [github.com/sipeed/picoclaw/pkg/a.test]\r\n"+
		"pkg\\a\\a_test.go:4:12: undefined: y\r\n"+
		"FAIL\tgithub.com/sipeed/picoclaw/pkg/a [build failed]\r\n"+
		"could not start: port in use\r\n"+
		"FAIL\tgithub.com/sipeed/picoclaw/pkg/b\t0.1s\r\n",
		"::error file=pkg/a/a_test.go,line=4,title=pkg/a does not build::pkg/a%0Apkg\\a\\a_test.go:4:12: undefined: y",
		"::error title=pkg/b::pkg/b%0Acould not start: port in use")
}

func TestNode(t *testing.T) {
	expect(t, `✖ adds up (1.4ms)
✔ fine (0.3ms)

✖ failing tests:

test at scripts/turn-state.test.mjs:2:1
✖ adds up (1.4ms)
  AssertionError [ERR_ASSERTION]: 1 == 2
      at TestContext.<anonymous> (file:///x/t.test.mjs:2:30) {
    actual: 1,
`, "::error file=web/frontend/scripts/turn-state.test.mjs,line=2,title=adds up::AssertionError [ERR_ASSERTION]: 1 == 2")
}

func TestLimitAndEmptyLog(t *testing.T) {
	var log strings.Builder
	for i := range 14 {
		fmt.Fprintf(&log, "--- FAIL: TestN%d (0.00s)\n    a_test.go:1: x\n", i)
	}
	log.WriteString("FAIL\tgithub.com/sipeed/picoclaw/pkg/a\t0.1s\n")
	got := annotate(log.String())
	if len(got) != maxAnnotations {
		t.Fatalf("got %d annotations", len(got))
	}
	if want := "::error title=5 more failed::TestN9%0ATestN10%0ATestN11%0ATestN12%0ATestN13"; got[9] != want {
		t.Errorf("got %q, want %q", got[9], want)
	}
	if got := annotate("ok  \tpkg\t0.1s\n"); len(got) != 1 || !strings.Contains(got[0], "No failed test found") {
		t.Errorf("empty log: %q", got)
	}
}

func TestSecretsAreHidden(t *testing.T) {
	// Built from parts so that secret scanners do not report this file.
	part := "abcdEFGH1234"
	long := strings.Repeat("a1B2", 12)
	redact := newRedactor([]string{"MY_API_TOKEN=plain-value-" + part, "SHELL=/bin/bash"})
	for _, text := range []string{
		"got sk-" + part + "zz",
		"header Authorization: Bearer " + part,
		`body {"api_key":"` + part + `"}`,
		`body {\"password\": \"` + part + `\"}`,
		"password = '" + part + " with space'",
		"GET https://host/x?access_token=" + part + "&a=1",
		"dial https://user:" + part + "@host/path",
		"mail " + part + "@example.com",
		"env plain-value-" + part,
		"raw " + long + part,
		"-----BEGIN RSA PRIVATE KEY-----\n" + part + "\nmore",
		strings.Repeat("x ", maxLineLength/2-3) + "sk-" + part,
	} {
		got := redact(text)
		if strings.Contains(got, part) || strings.Contains(got, part[:4]) || strings.Contains(got, "with space") {
			t.Errorf("secret is visible: %q", got)
		}
	}
	for _, text := range []string{
		"shell_test.go:12: want 3 tokens, got 4",
		"/tmp/TestShellTool_RelativePathWithSlashAllowed3287963684/001/a.py: path outside working dir",
	} {
		if got := redact(text); got != text {
			t.Errorf("changed %q to %q", text, got)
		}
	}
}
