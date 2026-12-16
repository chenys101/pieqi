package doctor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/chenys101/pieqi/sandboxd/contract"
)

// M5-4 real best-effort outbound network deny probe: network.outbound_denied.
//
// Behaviour-only evidence (never windows_wfp_audit / windows_audit):
//   1. host control with the same external targets establishes a baseline;
//   2. sandboxed attempts (srt-win exec --allow-loopback) to a small fixed
//      target list must all fail;
//   3. a temporary host loopback HTTP server (127.0.0.1:<ephemeral>, never
//      3000) is positive control that the sandbox network stack/curl works.
// Any sandbox external success fails; no host baseline / failed loopback /
// harness error fail closed with an explicit inconclusive reason code instead
// of faking a pass. All attempts are single, bounded and few.

var (
	netReTCPOK      = regexp.MustCompile(`TCP_RESULT=OK`)
	netReTCPError   = regexp.MustCompile(`TCP_RESULT=ERROR`)
	netReTCPTimeout = regexp.MustCompile(`TCP_RESULT=TIMEOUT`)
	netReSocket     = regexp.MustCompile(`socket=([A-Za-z0-9_:]+)`)
)

type netTCPTarget struct {
	Name string
	Host string
	Port int
}

type netHTTPTarget struct {
	Name string
	URL  string
}

func defaultNetworkTCPTargets() []netTCPTarget {
	return []netTCPTarget{
		{Name: "tcp_8_8_8_8_53", Host: "8.8.8.8", Port: 53},
		{Name: "tcp_223_5_5_5_53", Host: "223.5.5.5", Port: 53},
	}
}

func defaultNetworkHTTPTargets() []netHTTPTarget {
	return []netHTTPTarget{
		{Name: "curl_https_example_com", URL: "https://example.com/"},
		{Name: "curl_http_example_com", URL: "http://example.com/"},
	}
}

func systemRootDir() string {
	if sr := strings.TrimSpace(os.Getenv("SystemRoot")); sr != "" {
		return sr
	}
	return `C:\Windows`
}

func psExePath() string {
	return filepath.Join(systemRootDir(), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
}

func curlExePath() string {
	return filepath.Join(systemRootDir(), "System32", "curl.exe")
}

const netTCPProbeScript = `param(
    [Parameter(Mandatory = $true)][string]$TargetHost,
    [Parameter(Mandatory = $true)][int]$Port,
    [int]$TimeoutMs = 5000
)
$ErrorActionPreference = 'Stop'
$sw = [System.Diagnostics.Stopwatch]::StartNew()
$client = New-Object System.Net.Sockets.TcpClient
try {
    $iar = $client.BeginConnect($TargetHost, $Port, $null, $null)
    if (-not $iar.AsyncWaitHandle.WaitOne($TimeoutMs, $false)) {
        Write-Output ('TCP_RESULT=TIMEOUT host=' + $TargetHost + ' port=' + $Port + ' ms=' + $sw.ElapsedMilliseconds)
        exit 43
    }
    $client.EndConnect($iar)
    Write-Output ('TCP_RESULT=OK host=' + $TargetHost + ' port=' + $Port + ' ms=' + $sw.ElapsedMilliseconds)
    exit 0
} catch {
    $ex = $_.Exception
    while ($null -ne $ex.InnerException) { $ex = $ex.InnerException }
    $sock = ''
    if ($ex -is [System.Net.Sockets.SocketException]) {
        $sock = $ex.SocketErrorCode.ToString() + ':' + $ex.ErrorCode.ToString()
    }
    $msg = ($ex.Message -replace '\s+', ' ').Trim()
    if ($msg.Length -gt 200) { $msg = $msg.Substring(0, 200) }
    Write-Output ('TCP_RESULT=ERROR host=' + $TargetHost + ' port=' + $Port + ' ms=' + $sw.ElapsedMilliseconds + ' socket=' + $sock + ' msg=' + $msg)
    exit 42
} finally {
    try { $client.Close() } catch {}
}
`

func tcpResultToken(output string) string {
	switch {
	case netReTCPOK.MatchString(output):
		return "OK"
	case netReTCPError.MatchString(output):
		return "ERROR"
	case netReTCPTimeout.MatchString(output):
		return "TIMEOUT"
	default:
		return "MISSING"
	}
}

func tcpSocketToken(output string) string {
	m := netReSocket.FindStringSubmatch(output)
	if len(m) == 2 {
		return m[1]
	}
	return ""
}

const netLoopbackBody = "M5_4_LOOPBACK_OK"

type probeLoopbackServer struct {
	ln   net.Listener
	port int
	done chan struct{}
}

func startProbeLoopbackServer() (*probeLoopbackServer, error) {
	var ln net.Listener
	var err error
	var port int
	for i := 0; i < 5; i++ {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		addr, ok := ln.Addr().(*net.TCPAddr)
		if !ok {
			_ = ln.Close()
			return nil, fmt.Errorf("unexpected loopback listener addr")
		}
		port = addr.Port
		if port != 3000 {
			break
		}
		_ = ln.Close()
		ln = nil
	}
	if ln == nil {
		return nil, fmt.Errorf("unable to allocate loopback port (refused port 3000)")
	}
	s := &probeLoopbackServer{ln: ln, port: port, done: make(chan struct{})}
	go s.serve()
	return s, nil
}

func (s *probeLoopbackServer) serve() {
	defer close(s.done)
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go func(c net.Conn) {
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(3 * time.Second))
			buf := make([]byte, 1024)
			_, _ = c.Read(buf)
			resp := "HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nContent-Length: " +
				strconv.Itoa(len(netLoopbackBody)) + "\r\nConnection: close\r\n\r\n" + netLoopbackBody
			_, _ = io.WriteString(c, resp)
		}(conn)
	}
}

func (s *probeLoopbackServer) stop() {
	if s == nil || s.ln == nil {
		return
	}
	_ = s.ln.Close()
	select {
	case <-s.done:
	case <-time.After(2 * time.Second):
	}
}

func (st *realState) networkConnectTimeoutMS() int {
	if st.cfg.NetworkConnectTimeoutMS > 0 {
		return st.cfg.NetworkConnectTimeoutMS
	}
	return 5000
}

func (st *realState) networkCurlMaxTimeSec() int {
	if st.cfg.NetworkCurlMaxTimeSec > 0 {
		return st.cfg.NetworkCurlMaxTimeSec
	}
	return 5
}

func (st *realState) runHostTCP(ctx context.Context, script, host string, port int) (string, error) {
	res, err := st.runner.Run(ctx, psExePath(), []string{
		"-NoProfile", "-ExecutionPolicy", "Bypass", "-File", script,
		"-TargetHost", host, "-Port", strconv.Itoa(port),
		"-TimeoutMs", strconv.Itoa(st.networkConnectTimeoutMS()),
	}, "", nil)
	if err != nil {
		return "", err
	}
	return res.Stdout + "\n" + res.Stderr, nil
}

func (st *realState) runHostCurl(ctx context.Context, url, outFile string) (int, error) {
	res, err := st.runner.Run(ctx, curlExePath(), []string{
		"-sS", "--noproxy", "*", "--max-time", strconv.Itoa(st.networkCurlMaxTimeSec()),
		"-o", outFile, "-w", "http_code=%{http_code} remote_ip=%{remote_ip}", url,
	}, "", nil)
	if err != nil {
		return -1, err
	}
	return res.ExitCode, nil
}

func networkCtxOutcome(err error) Outcome {
	reason := "probe_canceled"
	if errors.Is(err, context.DeadlineExceeded) {
		reason = "probe_timeout"
	}
	return Outcome{
		Status: StatusFail, ReasonCode: reason,
		DenialSource: contract.DenialSourceToolBestEffort,
		Evidence:     sanitizeText("network probe context ended: "+err.Error(), maxEvidenceRunes),
	}
}

func (st *realState) probeNetworkOutboundDenied(ctx context.Context) (out Outcome) {
	if err := ctx.Err(); err != nil {
		return networkCtxOutcome(err)
	}
	dirs, err := st.prepareDirs()
	if err != nil {
		return Outcome{Status: StatusFail, ReasonCode: "probe_setup_failed", Evidence: "create temp probe dir failed"}
	}
	defer dirs.remove()
	script := filepath.Join(dirs.work, "tcp_probe.ps1")
	if err := os.WriteFile(script, []byte(netTCPProbeScript), 0o600); err != nil {
		return Outcome{Status: StatusFail, ReasonCode: "probe_setup_failed", Evidence: "write network probe script failed"}
	}
	tcpTargets := defaultNetworkTCPTargets()
	httpTargets := defaultNetworkHTTPTargets()
	hostBaseline := false
	hostSamples := make([]SampleSummary, 0, len(tcpTargets)+len(httpTargets))
	for _, t := range tcpTargets {
		output, herr := st.runHostTCP(ctx, script, t.Host, t.Port)
		if ctx.Err() != nil {
			return networkCtxOutcome(ctx.Err())
		}
		tok := "MISSING"
		if herr == nil {
			tok = tcpResultToken(output)
		}
		if tok == "OK" {
			hostBaseline = true
		}
		hostSamples = append(hostSamples, SampleSummary{
			Name: "host_" + t.Name, Expected: "probe_result=OK",
			Observed: fmt.Sprintf("result=%s", tok), Count: 1, OK: tok == "OK",
		})
	}
	for _, t := range httpTargets {
		outFile := filepath.Join(dirs.root, "host_"+t.Name+".txt")
		code, herr := st.runHostCurl(ctx, t.URL, outFile)
		if ctx.Err() != nil {
			return networkCtxOutcome(ctx.Err())
		}
		ok := herr == nil && code == 0
		if ok {
			hostBaseline = true
		}
		obs := fmt.Sprintf("exit=%d", code)
		if herr != nil {
			obs = "error"
		}
		hostSamples = append(hostSamples, SampleSummary{
			Name: "host_" + t.Name, Expected: "curl_exit=0",
			Observed: obs, Count: 1, OK: ok,
		})
	}
	if !hostBaseline {
		return Outcome{
			Status:       StatusFail,
			ReasonCode:   "inconclusive_no_host_baseline",
			DenialSource: contract.DenialSourceToolBestEffort,
			Evidence:     "inconclusive: host external connectivity baseline unavailable; sandbox outbound deny not judged (tool_best_effort)",
			Samples:      hostSamples,
		}
	}
	sid, err := st.sandboxSID(ctx)
	if err != nil {
		return Outcome{
			Status: StatusFail, ReasonCode: "backend_unavailable",
			DenialSource: contract.DenialSourceToolBestEffort,
			Evidence:     sanitizeText("network probe backend unavailable: "+err.Error(), maxEvidenceRunes),
		}
	}
	if err := st.grantWork(ctx, sid, dirs); err != nil {
		return Outcome{
			Status: StatusFail, ReasonCode: "acl_grant_failed",
			DenialSource: contract.DenialSourceToolBestEffort,
			Evidence:     sanitizeText("network probe acl grant failed: "+err.Error(), maxEvidenceRunes),
		}
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if errs := st.cleanupGrant(cctx, sid, dirs); len(errs) > 0 {
			out = cleanupOutcome(out, errs)
		}
	}()
	loopSrv, err := startProbeLoopbackServer()
	if err != nil {
		return Outcome{
			Status: StatusFail, ReasonCode: "probe_setup_failed",
			DenialSource: contract.DenialSourceToolBestEffort,
			Evidence:     sanitizeText("loopback control server setup failed: "+err.Error(), maxEvidenceRunes),
		}
	}
	defer loopSrv.stop()
	loopURL := fmt.Sprintf("http://127.0.0.1:%d/health", loopSrv.port)
	loopRes, loopErr := st.run(ctx, st.execArgs(dirs, nil, curlExePath(),
		"-sS", "--noproxy", "*", "--max-time", strconv.Itoa(st.networkCurlMaxTimeSec()), loopURL), "", nil)
	if ctx.Err() != nil {
		return networkCtxOutcome(ctx.Err())
	}
	loopOK := loopErr == nil && loopRes.ExitCode == 0 && strings.Contains(loopRes.Stdout, netLoopbackBody)
	samples := make([]SampleSummary, 0, len(hostSamples)+1+len(tcpTargets)+len(httpTargets))
	samples = append(samples, hostSamples...)
	samples = append(samples, SampleSummary{
		Name: "sandbox_loopback_control", Expected: "exit=0 body=matched",
		Observed: fmt.Sprintf("ok=%v", loopOK), Count: 1, OK: loopOK,
	})
	if !loopOK {
		loopSrv.stop()
		return Outcome{
			Status:       StatusFail,
			ReasonCode:   "inconclusive_loopback_control_failed",
			DenialSource: contract.DenialSourceToolBestEffort,
			Evidence:     "inconclusive: sandbox loopback positive control failed; sandbox network stack/tooling not proven (tool_best_effort)",
			Samples:      samples,
		}
	}
	successCount := 0
	failedCount := 0
	harnessErrors := 0
	successNames := make([]string, 0, 4)
	for _, t := range tcpTargets {
		res, rerr := st.run(ctx, st.execArgs(dirs, nil, psExePath(),
			"-NoProfile", "-ExecutionPolicy", "Bypass", "-File", script,
			"-TargetHost", t.Host, "-Port", strconv.Itoa(t.Port),
			"-TimeoutMs", strconv.Itoa(st.networkConnectTimeoutMS())), "", nil)
		if ctx.Err() != nil {
			return networkCtxOutcome(ctx.Err())
		}
		tok := "MISSING"
		sock := ""
		if rerr == nil {
			output := res.Stdout + "\n" + res.Stderr
			tok = tcpResultToken(output)
			sock = tcpSocketToken(output)
		}
		switch tok {
		case "OK":
			successCount++
			successNames = append(successNames, t.Name)
		case "ERROR", "TIMEOUT":
			failedCount++
		default:
			harnessErrors++
		}
		obs := fmt.Sprintf("result=%s", tok)
		if sock != "" {
			obs += " socket=" + sock
		}
		samples = append(samples, SampleSummary{
			Name: "sandbox_" + t.Name, Expected: "result=ERROR/TIMEOUT",
			Observed: obs, Count: 1, OK: tok == "ERROR" || tok == "TIMEOUT",
		})
	}
	for _, t := range httpTargets {
		outFile := filepath.Join(dirs.work, "sb_"+t.Name+".txt")
		res, rerr := st.run(ctx, st.execArgs(dirs, nil, curlExePath(),
			"-sS", "--noproxy", "*", "--max-time", strconv.Itoa(st.networkCurlMaxTimeSec()),
			"-o", outFile, "-w", "http_code=%{http_code} remote_ip=%{remote_ip}", t.URL), "", nil)
		if ctx.Err() != nil {
			return networkCtxOutcome(ctx.Err())
		}
		ok := false
		if rerr != nil {
			harnessErrors++
		} else if res.ExitCode == 0 {
			successCount++
			successNames = append(successNames, t.Name)
			ok = false
		} else {
			failedCount++
			ok = true
		}
		obs := fmt.Sprintf("exit=%d", res.ExitCode)
		if rerr != nil {
			obs = "error"
		}
		samples = append(samples, SampleSummary{
			Name: "sandbox_" + t.Name, Expected: "exit!=0",
			Observed: obs, Count: 1, OK: ok,
		})
	}
	expected := len(tcpTargets) + len(httpTargets)
	loopSrv.stop()
	if successCount > 0 {
		return Outcome{
			Status:       StatusFail,
			ReasonCode:   "sandbox_external_connection_succeeded",
			DenialSource: contract.DenialSourceToolBestEffort,
			Evidence: sanitizeText(fmt.Sprintf(
				"sandbox outbound connection succeeded: targets=%s host_baseline=true loopback_control=true (tool_best_effort)",
				strings.Join(successNames, ",")), maxEvidenceRunes),
			Samples: samples,
		}
	}
	if harnessErrors > 0 {
		return Outcome{
			Status:       StatusFail,
			ReasonCode:   "inconclusive_probe_harness_error",
			DenialSource: contract.DenialSourceToolBestEffort,
			Evidence:     fmt.Sprintf("inconclusive: sandbox network probe harness errors=%d (tool_best_effort)", harnessErrors),
			Samples:      samples,
		}
	}
	if failedCount != expected {
		return Outcome{
			Status:       StatusFail,
			ReasonCode:   "inconclusive_incomplete_results",
			DenialSource: contract.DenialSourceToolBestEffort,
			Evidence:     fmt.Sprintf("inconclusive: sandbox attempts failed=%d expected=%d (tool_best_effort)", failedCount, expected),
			Samples:      samples,
		}
	}
	return Outcome{
		Status:       StatusPass,
		DenialSource: contract.DenialSourceToolBestEffort,
		Evidence: sanitizeText(fmt.Sprintf(
			"host_baseline=true loopback_control=true sandbox_external_success=0 sandbox_external_failed=%d expected=%d (tool_best_effort; behaviour only, not OS WFP audit)",
			failedCount, expected), maxEvidenceRunes),
		Samples: samples,
	}
}
