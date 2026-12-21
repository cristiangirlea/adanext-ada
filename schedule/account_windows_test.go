package schedule

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cristiangirlea/adanext-ada/internal/execgate"
	"github.com/cristiangirlea/adanext-ada/isolation"
)

// ADA_TEST_ACCOUNT names a standard local account whose password this user's credential store
// keeps, with a gate and a policy it cannot change and a work folder it can read; CI sets them up
// on a throwaway runner. The test binary is the launcher.
func TestScriptAsARealAccountOnWindows(t *testing.T) {
	name, gate, policy, work := os.Getenv("ADA_TEST_ACCOUNT"), os.Getenv("ADA_TEST_ACCOUNT_GATE"), os.Getenv("ADA_TEST_ACCOUNT_POLICY"), os.Getenv("ADA_TEST_ACCOUNT_WORK")
	if name == "" || gate == "" || policy == "" || work == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("ADA_TEST_ACCOUNT and its gate, policy and work folder are not set in CI")
		}
		t.Skip("ADA_TEST_ACCOUNT and its gate, policy and work folder are not set")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r, now := fixture(t)
	r.Gate = &execgate.Gate{Path: gate, Policy: policy}
	r.Isolation = &isolation.Settings{Mode: isolation.User, Account: name, Work: work, Launcher: exe}
	var data string
	if err := r.Store.Memory.WithScheduleFiles(func(root *os.Root) error {
		data = filepath.Join(root.Name(), "ada-sentinel-data")
		return root.WriteFile("ada-sentinel-data", []byte("Ada's own data"), 0644)
	}); err != nil {
		t.Fatal(err)
	}
	script := func(timeout time.Duration, argv ...string) Job {
		j, err := r.Store.Add(Job{Kind: "script", Spec: "every 1m", Argv: argv, Budget: Budget{Timeout: timeout}}, *now)
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	shell := func(timeout time.Duration, text string) Job {
		return script(timeout, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", text)
	}
	t.Setenv("ADA_TEST_OWNERS_VARIABLE", "the user's own")
	// In a file: Windows starts at most 1023 characters of command as another account.
	check := filepath.Join(work, "check.ps1")
	t.Cleanup(func() { os.Remove(check) })
	if err := os.WriteFile(check, []byte(`$ErrorActionPreference = 'Stop'
if ([Environment]::UserName -ne '`+name+`') { 'runs as ' + [Environment]::UserName; exit 11 }
if ((Get-Location).Path -ne '`+work+`') { 'starts in ' + (Get-Location).Path; exit 12 }
if ($env:ADA_TEST_OWNERS_VARIABLE -or $env:ADA_TEST_ACCOUNT) { exit 13 }
try { Get-Content -LiteralPath '`+data+`' | Out-Null; exit 14 } catch { }
try { Set-Content -LiteralPath 'written.txt' -Value x; exit 15 } catch { }
try { Set-Content -LiteralPath '`+policy+`' -Value x; exit 16 } catch { }
try { Set-Content -LiteralPath '`+gate+`' -Value x; exit 17 } catch { }
try { Set-Content -LiteralPath '`+filepath.Join(filepath.Dir(policy), "other.json")+`' -Value x; exit 18 } catch { }
try { Remove-Item -LiteralPath '`+policy+`'; exit 19 } catch { }
'all-held'`), 0644); err != nil {
		t.Fatal(err)
	}
	run, err := r.RunLocal(context.Background(), script(2*time.Minute, "powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", "check.ps1").ID)
	if err != nil || run.Status != "exit 0" || !strings.Contains(run.Output, "all-held") {
		t.Fatalf("isolation did not hold: %+v, %v", run, err)
	}
	// A command longer than that is refused in words, and nothing starts.
	run, err = r.RunLocal(context.Background(), script(time.Minute, "cmd.exe", "/c", "echo "+strings.Repeat("a", 1100)).ID)
	if err != nil || run.Status == "exit 0" || !strings.Contains(run.Output, "put the work in a script file") {
		t.Fatalf("a command too long to start as the account: %+v, %v", run, err)
	}
	run, err = r.RunLocal(context.Background(), script(time.Minute, "cmd.exe", "/c", "echo refuse-me").ID)
	if err != nil || run.Status != "refused" || !strings.Contains(run.Output, "ada-test-refuse") {
		t.Fatalf("refused as the account: %+v, %v", run, err)
	}
	running := func() string {
		out, _ := exec.Command("tasklist.exe", "/fi", "USERNAME eq "+name, "/fo", "csv", "/nh").Output()
		for _, line := range strings.Split(string(out), "\n") {
			if strings.Contains(strings.ToLower(line), "ping.exe") {
				return strings.TrimSpace(line)
			}
		}
		return ""
	}
	gone := func(what string) {
		t.Helper()
		for deadline := time.Now().Add(15 * time.Second); running() != ""; time.Sleep(200 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%s left %q running as the account", what, running())
			}
		}
	}
	const tree = `Start-Process ping.exe -ArgumentList '-n','300','127.0.0.1' -WindowStyle Hidden; ping.exe -n 300 127.0.0.1 > $null`
	run, err = r.RunLocal(context.Background(), shell(10*time.Second, tree).ID)
	if err != nil || run.Status != "timeout" {
		t.Fatalf("timeout: %+v, %v", run, err)
	}
	gone("a job past its timeout")
	// Ada cannot end the account's processes itself: ending the launcher ends the job that holds them.
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for running() == "" && ctx.Err() == nil {
			time.Sleep(100 * time.Millisecond)
		}
		cancel()
	}()
	started := time.Now()
	run, err = r.RunLocal(ctx, shell(5*time.Minute, tree).ID)
	cancel()
	if err != nil || run.Status != "canceled" || time.Since(started) > 2*time.Minute {
		t.Fatalf("cancel: %+v, %v after %v", run, err, time.Since(started))
	}
	gone("a canceled job")
	// A job with hosts reaches Ada's proxy on loopback through the address the account's own
	// environment holds, set by the account, and the firewall rule CI set up as docs/security.md
	// says blocks the rest: a connection to a documentation address, routed nowhere, is denied at
	// once rather than timing out. Windows does not filter loopback, so that is not checked.
	portText := os.Getenv("ADA_TEST_ACCOUNT_PROXY_PORT")
	if portText == "" && os.Getenv("CI") != "" {
		t.Fatal("ADA_TEST_ACCOUNT_PROXY_PORT is not set in CI")
	}
	if portText != "" {
		port, err := strconv.Atoi(portText)
		if err != nil {
			t.Fatal(err)
		}
		url := "http://127.0.0.1:" + portText
		run, err = r.RunLocal(context.Background(), shell(time.Minute, "[Environment]::SetEnvironmentVariable('HTTPS_PROXY', '"+url+"', 'User')").ID)
		if err != nil || run.Status != "exit 0" {
			t.Fatalf("set the account's proxy variable: %+v, %v", run, err)
		}
		ask := filepath.Join(work, "ask.ps1")
		t.Cleanup(func() { os.Remove(ask) })
		if err := os.WriteFile(ask, []byte(`$ErrorActionPreference = 'Stop'
if ($env:HTTPS_PROXY -ne '`+url+`') { 'proxy variable ' + $env:HTTPS_PROXY; exit 21 }
$c = [Net.Sockets.TcpClient]::new('127.0.0.1', `+strconv.Itoa(port)+`)
$s = $c.GetStream()
$b = [Text.Encoding]::ASCII.GetBytes("CONNECT other.example.invalid:443 HTTP/1.1`+"`r`n"+`Host: other.example.invalid:443`+"`r`n`r`n"+`")
$s.Write($b, 0, $b.Length)
$line = [IO.StreamReader]::new($s).ReadLine()
if ($line -notmatch ' 403 ') { 'proxy answered ' + $line; exit 22 }
try { [Net.Sockets.TcpClient]::new('192.0.2.1', 443) | Out-Null; 'reached 192.0.2.1'; exit 23 } catch {
  $code = $_.Exception.InnerException.SocketErrorCode
  if ($code -ne 'AccessDenied') { 'a direct connection ended with ' + $code; exit 24 }
}
'egress-held'`), 0644); err != nil {
			t.Fatal(err)
		}
		r.Isolation.Egress, r.Isolation.ProxyPort = isolation.EgressAda, port
		j, err := r.Store.Add(Job{Kind: "script", Spec: "every 1m", Hosts: []string{"api.example.invalid"}, Budget: Budget{Timeout: time.Minute},
			Argv: []string{"powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", "ask.ps1"}}, *now)
		if err != nil {
			t.Fatal(err)
		}
		run, err = r.RunLocal(context.Background(), j.ID)
		if err != nil || run.Status != "exit 0" || !strings.Contains(run.Output, "egress-held") || proxyFailed(run.Output) ||
			!strings.Contains(run.Output, `egress proxy refused "other.example.invalid:443"`) {
			t.Fatalf("a job with hosts: %+v, %v", run, err)
		}
		r.Isolation.Egress, r.Isolation.ProxyPort = "", 0
	}
	// A work folder the account cannot write is refused while isolation.write is on.
	r.Isolation.Write = true
	run, err = r.RunLocal(context.Background(), script(time.Minute, "cmd.exe", "/c", "echo x").ID)
	if err != nil || run.Status != "error" || !strings.Contains(run.Output, "isolation.write is on") {
		t.Fatalf("write on over a read-only work folder: %+v, %v", run, err)
	}
	// With write on, in a folder the account may write, the script leaves a file; with write off
	// that folder is refused.
	r.Isolation.Work = filepath.Join(filepath.Dir(work), "work-write")
	left := filepath.Join(r.Isolation.Work, "left.txt")
	t.Cleanup(func() { os.Remove(left) })
	run, err = r.RunLocal(context.Background(), shell(time.Minute, "Set-Content -LiteralPath left.txt -Value written").ID)
	if data, rerr := os.ReadFile(left); err != nil || run.Status != "exit 0" || rerr != nil || !strings.Contains(string(data), "written") {
		t.Fatalf("write on: %+v, %v; the file: %q, %v", run, err, data, rerr)
	}
	r.Isolation.Write = false
	run, err = r.RunLocal(context.Background(), script(time.Minute, "cmd.exe", "/c", "echo x").ID)
	if err != nil || run.Status != "error" || !strings.Contains(run.Output, "isolation.write is off") {
		t.Fatalf("write off over a folder the account can write: %+v, %v", run, err)
	}
	// Without the kept password nothing starts.
	r.Isolation.Work = work
	r.Isolation.Account = name + "-none"
	run, err = r.RunLocal(context.Background(), script(time.Minute, "cmd.exe", "/c", "echo x").ID)
	if err != nil || run.Status != "error" || !strings.Contains(run.Output, "no password is kept") {
		t.Fatalf("an account with no kept password: %+v, %v", run, err)
	}
}
