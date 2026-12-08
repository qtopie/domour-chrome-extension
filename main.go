package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ChromeMessage defines the format of JSON packets exchanged between Go and Chrome
type ChromeMessage struct {
	Type   string `json:"type"`
	Token  string `json:"token,omitempty"`
	Action string `json:"action,omitempty"`
	URL    string `json:"url,omitempty"`
	Status string `json:"status,omitempty"`
	Data   string `json:"data,omitempty"`
	Level  string `json:"level,omitempty"`
	Msg    string `json:"message,omitempty"`
}

// Job defines the format of the job payload
type Job struct {
	Token  string `json:"token"`
	Action string `json:"action"`
	URL    string `json:"url"`
}

// VproxyProfilePayload defines proxy profile format
type VproxyProfilePayload struct {
	ID         string   `json:"id,omitempty"`
	Name       string   `json:"name"`
	Mode       string   `json:"mode"`
	Scheme     string   `json:"scheme,omitempty"`
	Host       string   `json:"host,omitempty"`
	Port       int      `json:"port,omitempty"`
	BypassList []string `json:"bypassList,omitempty"`
	PacType    string   `json:"pacType,omitempty"`
	PacURL     string   `json:"pacUrl,omitempty"`
	PacScript  string   `json:"pacScript,omitempty"`
	Color      string   `json:"color,omitempty"`
}

type VproxySyncFile struct {
	Token        string                 `json:"token,omitempty"`
	Profiles     []VproxyProfilePayload `json:"profiles"`
	AutoSelectID string                 `json:"autoSelectId,omitempty"`
}

// MCP JSON-RPC Protocol Structs
type JSONRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      interface{}     `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type JSONRPCResponse struct {
	JSONRPC string      `json:"jsonrpc"`
	ID      interface{} `json:"id"`
	Result  interface{} `json:"result,omitempty"`
	Error   interface{} `json:"error,omitempty"`
}

type MCPTool struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	InputSchema interface{} `json:"inputSchema"`
}

type CallToolParams struct {
	Name      string                 `json:"name"`
	Arguments map[string]interface{} `json:"arguments"`
}

var (
	validToken          string
	tokenLock           sync.RWMutex
	writeMu             sync.Mutex
	logFile             *os.File
	pendingResponseMu   sync.Mutex
	pendingResponseChan chan ChromeMessage

	upstreamCacheMu           sync.Mutex
	cachedUpstreamResult      string
	cachedBestUpstream        string
	cachedUpstreamExpires     time.Time
	cachedUpstreamFingerprint string
)

const defaultGoogleProbeURL = "https://www.google.com/generate_204"

type upstreamProbeResult struct {
	Upstream     string        `json:"upstream"`
	PACDirective string        `json:"pac_directive"`
	OK           bool          `json:"ok"`
	L4OK         bool          `json:"l4_ok"`
	L7OK         bool          `json:"l7_ok"`
	HTTPStatus   int           `json:"http_status"`
	LatencyMs    int64         `json:"latency_ms"`
	Error        string        `json:"error,omitempty"`
	latency      time.Duration `json:"-"`
}

// dialSOCKS5 establishes a SOCKS5 CONNECT tunnel through proxyAddr to targetAddr (host:port).
func dialSOCKS5(ctx context.Context, proxyAddr, targetAddr string) (net.Conn, error) {
	host, portStr, err := net.SplitHostPort(targetAddr)
	if err != nil {
		return nil, err
	}
	portNum, err := strconv.Atoi(portStr)
	if err != nil || portNum <= 0 || portNum > 65535 {
		return nil, fmt.Errorf("invalid target port: %s", portStr)
	}
	if len(host) > 255 {
		return nil, fmt.Errorf("target hostname too long")
	}

	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		return nil, err
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}

	// Greeting: VER=5, NMETHODS=1, METHOD=0 (NO AUTH)
	if _, err := conn.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		conn.Close()
		return nil, err
	}
	greetResp := make([]byte, 2)
	if _, err := io.ReadFull(conn, greetResp); err != nil {
		conn.Close()
		return nil, err
	}
	if greetResp[0] != 0x05 || greetResp[1] != 0x00 {
		conn.Close()
		return nil, fmt.Errorf("socks5 auth rejected: %v", greetResp)
	}

	// CONNECT request: VER=5, CMD=1 (CONNECT), RSV=0, ATYP=3 (DOMAINNAME)
	req := make([]byte, 0, 7+len(host))
	req = append(req, 0x05, 0x01, 0x00, 0x03, byte(len(host)))
	req = append(req, []byte(host)...)
	req = append(req, byte(portNum>>8), byte(portNum&0xff))
	if _, err := conn.Write(req); err != nil {
		conn.Close()
		return nil, err
	}

	hdr := make([]byte, 4)
	if _, err := io.ReadFull(conn, hdr); err != nil {
		conn.Close()
		return nil, err
	}
	if hdr[0] != 0x05 || hdr[1] != 0x00 {
		conn.Close()
		return nil, fmt.Errorf("socks5 connect failed: rep=%d", hdr[1])
	}

	// Drain BND.ADDR + BND.PORT based on ATYP
	var addrLen int
	switch hdr[3] {
	case 0x01:
		addrLen = 4
	case 0x04:
		addrLen = 16
	case 0x03:
		lb := make([]byte, 1)
		if _, err := io.ReadFull(conn, lb); err != nil {
			conn.Close()
			return nil, err
		}
		addrLen = int(lb[0])
	default:
		conn.Close()
		return nil, fmt.Errorf("socks5 unknown atyp=%d", hdr[3])
	}
	discard := make([]byte, addrLen+2)
	if _, err := io.ReadFull(conn, discard); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

func probeUpstreamL7(scheme, addr, probeURL string, timeout time.Duration) (int, time.Duration, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	var transport *http.Transport
	if scheme == "SOCKS5" || scheme == "SOCKS" {
		transport = &http.Transport{
			DialContext: func(dialCtx context.Context, network, targetAddr string) (net.Conn, error) {
				return dialSOCKS5(dialCtx, addr, targetAddr)
			},
			DisableKeepAlives: true,
		}
	} else {
		proxyURL, err := url.Parse(strings.ToLower(scheme) + "://" + addr)
		if err != nil {
			return 0, 0, err
		}
		transport = &http.Transport{
			Proxy:             http.ProxyURL(proxyURL),
			DisableKeepAlives: true,
		}
	}
	defer transport.CloseIdleConnections()

	client := &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, probeURL, nil)
	if err != nil {
		return 0, 0, err
	}

	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return 0, 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	latency := time.Since(start)
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return resp.StatusCode, latency, fmt.Errorf("unexpected HTTP status %d", resp.StatusCode)
	}
	return resp.StatusCode, latency, nil
}

func probeUpstreamWithURL(upStr, probeURL string, timeout time.Duration) upstreamProbeResult {
	res := upstreamProbeResult{Upstream: upStr}
	idx := strings.Index(upStr, "://")
	if idx == -1 {
		res.Error = "missing scheme"
		return res
	}
	scheme := strings.ToUpper(upStr[:idx])
	addr := upStr[idx+3:]

	var pacDirective string
	if scheme == "SOCKS5" || scheme == "SOCKS" {
		pacDirective = fmt.Sprintf("SOCKS5 %s; SOCKS %s", addr, addr)
	} else if scheme == "HTTP" || scheme == "HTTPS" {
		pacDirective = fmt.Sprintf("PROXY %s", addr)
	} else {
		res.Error = "unsupported scheme"
		return res
	}
	res.PACDirective = pacDirective

	// Stage 1: L4 TCP & basic proxy protocol check (capped at 1200ms so dead nodes fail fast)
	l4Timeout := timeout
	if l4Timeout > 1200*time.Millisecond {
		l4Timeout = 1200 * time.Millisecond
	}
	l4Start := time.Now()
	conn, err := net.DialTimeout("tcp", addr, l4Timeout)
	if err != nil {
		res.Error = err.Error()
		return res
	}

	_ = conn.SetDeadline(time.Now().Add(l4Timeout))
	if scheme == "SOCKS5" || scheme == "SOCKS" {
		if _, err := conn.Write([]byte{0x05, 0x01, 0x00}); err != nil {
			conn.Close()
			res.Error = err.Error()
			return res
		}
		resp := make([]byte, 2)
		_, _ = io.ReadFull(conn, resp)
	} else if scheme == "HTTP" || scheme == "HTTPS" {
		if _, err := conn.Write([]byte("HEAD / HTTP/1.0\r\n\r\n")); err != nil {
			conn.Close()
			res.Error = err.Error()
			return res
		}
		buf := make([]byte, 4)
		_, _ = conn.Read(buf)
	}
	conn.Close()
	res.L4OK = true
	l4Latency := time.Since(l4Start)

	// If no L7 probeURL is specified, fall back to L4-only result (preserves unit test compatibility)
	if probeURL == "" {
		res.OK = true
		res.latency = l4Latency
		res.LatencyMs = l4Latency.Milliseconds()
		return res
	}

	// Stage 2: L7 Google status probe through the proxy tunnel
	status, l7Latency, l7Err := probeUpstreamL7(scheme, addr, probeURL, timeout)
	res.HTTPStatus = status
	if l7Err != nil {
		res.L7OK = false
		res.OK = false
		res.Error = l7Err.Error()
		return res
	}
	res.L7OK = true
	res.OK = true
	res.latency = l7Latency
	res.LatencyMs = l7Latency.Milliseconds()
	return res
}

func probeUpstream(upStr string, timeout time.Duration) upstreamProbeResult {
	return probeUpstreamWithURL(upStr, "", timeout)
}

func probeAllUpstreamsWithURL(upstreams []string, probeURL string, timeout time.Duration) ([]upstreamProbeResult, string) {
	if len(upstreams) == 0 {
		return nil, ""
	}

	var wg sync.WaitGroup
	results := make([]upstreamProbeResult, len(upstreams))

	for i, up := range upstreams {
		wg.Add(1)
		go func(idx int, target string) {
			defer wg.Done()
			results[idx] = probeUpstreamWithURL(target, probeURL, timeout)
		}(i, up)
	}
	wg.Wait()

	var liveResults []upstreamProbeResult
	var deadResults []upstreamProbeResult
	var allDirectives []string

	for _, r := range results {
		if r.PACDirective != "" {
			allDirectives = append(allDirectives, r.PACDirective)
		}
		if r.OK {
			liveResults = append(liveResults, r)
		} else {
			deadResults = append(deadResults, r)
		}
	}

	if len(liveResults) > 0 {
		sort.Slice(liveResults, func(i, j int) bool {
			return liveResults[i].latency < liveResults[j].latency
		})
		var pacList []string
		for _, lr := range liveResults {
			pacList = append(pacList, lr.PACDirective)
		}
		sortedAll := append(liveResults, deadResults...)
		return sortedAll, strings.Join(pacList, "; ")
	}

	if len(allDirectives) > 0 {
		return results, strings.Join(allDirectives, "; ")
	}
	return results, ""
}

func resolveSortedUpstreamString(upstreams []string, timeout time.Duration) string {
	_, pacStr := probeAllUpstreamsWithURL(upstreams, "", timeout)
	return pacStr
}

func extractUpstreamHost(up string) string {
	if idx := strings.Index(up, "://"); idx != -1 {
		return up[idx+3:]
	}
	return up
}

type bestUpstreamResponse struct {
	Best     string `json:"best"`
	BestHost string `json:"best_host"`
	OK       bool   `json:"ok"`
}

func resolveBestUpstream(upstreams []string, probeURL string, forceRefresh bool) bestUpstreamResponse {
	if len(upstreams) == 0 {
		return bestUpstreamResponse{OK: false}
	}
	fingerprint := strings.Join(upstreams, ",")
	if !forceRefresh && probeURL == defaultGoogleProbeURL {
		upstreamCacheMu.Lock()
		if time.Now().Before(cachedUpstreamExpires) && cachedUpstreamFingerprint == fingerprint {
			best := cachedBestUpstream
			upstreamCacheMu.Unlock()
			if best != "" {
				return bestUpstreamResponse{
					Best:     best,
					BestHost: extractUpstreamHost(best),
					OK:       true,
				}
			}
			return bestUpstreamResponse{OK: false}
		}
		upstreamCacheMu.Unlock()
	}

	results, sorted := probeAllUpstreamsWithURL(upstreams, probeURL, 4500*time.Millisecond)
	best := ""
	for _, r := range results {
		if r.OK {
			best = r.Upstream
			break
		}
	}

	if probeURL == defaultGoogleProbeURL {
		upstreamCacheMu.Lock()
		cachedUpstreamResult = sorted
		cachedBestUpstream = best
		cachedUpstreamFingerprint = fingerprint
		cachedUpstreamExpires = time.Now().Add(15 * time.Second)
		upstreamCacheMu.Unlock()
	}

	if best == "" {
		return bestUpstreamResponse{OK: false}
	}
	return bestUpstreamResponse{
		Best:     best,
		BestHost: extractUpstreamHost(best),
		OK:       true,
	}
}

func getCachedOrProbeUpstreams(upstreams []string, fingerprint string) string {
	upstreamCacheMu.Lock()
	if time.Now().Before(cachedUpstreamExpires) && cachedUpstreamFingerprint == fingerprint && cachedUpstreamResult != "" {
		res := cachedUpstreamResult
		upstreamCacheMu.Unlock()
		return res
	}
	upstreamCacheMu.Unlock()

	// Two-stage L4 + L7 Google status probe with 4500ms L7 timeout per upstream
	results, sorted := probeAllUpstreamsWithURL(upstreams, defaultGoogleProbeURL, 4500*time.Millisecond)
	best := ""
	for _, r := range results {
		if r.OK {
			best = r.Upstream
			break
		}
	}

	upstreamCacheMu.Lock()
	cachedUpstreamResult = sorted
	cachedBestUpstream = best
	cachedUpstreamFingerprint = fingerprint
	cachedUpstreamExpires = time.Now().Add(15 * time.Second)
	upstreamCacheMu.Unlock()

	return sorted
}

func main() {
	pendingResponseChan = make(chan ChromeMessage, 10)

	var err error
	logFile, err = os.OpenFile("bridge.log", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0666)
	if err != nil {
		log.SetOutput(os.Stderr)
	} else {
		defer logFile.Close()
		log.SetOutput(logFile)
	}

	log.Println("Bridge started. Waiting for INITIAL_AUTH on Stdin...")

	// 1. Initial Authentication Phase
	for {
		msgBytes, err := readMessage(os.Stdin)
		if err != nil {
			log.Fatalf("Error reading initial auth message: %v", err)
		}

		var msg ChromeMessage
		if err := json.Unmarshal(msgBytes, &msg); err != nil {
			log.Printf("Failed to parse initial auth message: %v", err)
			continue
		}

		if msg.Type == "INITIAL_AUTH" {
			if msg.Token == "" {
				log.Println("Received INITIAL_AUTH with empty token.")
				continue
			}
			tokenLock.Lock()
			validToken = msg.Token
			tokenLock.Unlock()
			log.Printf("Successfully authenticated. Token locked: %s", msg.Token)
			sendSystemLog("info", "Bridge authenticated and token locked.")
			break
		}
	}

	// 2. Start Keep-Alive Heartbeat
	go startHeartbeat()

	// 3. Start Polling for legacy file jobs & vproxy sync
	go startFilePolling()
	go startVproxyPolling()

	// 4. Embedded Streamable HTTP MCP Server
	bridgePort := 26888
	if envPort := os.Getenv("DOMOUR_BRIDGE_PORT"); envPort != "" {
		if p, err := strconv.Atoi(envPort); err == nil && p > 0 {
			bridgePort = p
		}
	} else {
		for _, arg := range os.Args[1:] {
			if strings.Contains(arg, "aabmgfmibdaooldioiblchkfaoffmjki") {
				bridgePort = 26889
				break
			}
		}
	}
	go startEmbeddedMCPServer(bridgePort)

	// 5. Main Event Loop: Native Messaging Pipe Reader
	for {
		msgBytes, err := readMessage(os.Stdin)
		if err != nil {
			if err == io.EOF {
				log.Println("Chrome closed connection. Exiting bridge.")
				break
			}
			log.Printf("Error reading message: %v", err)
			continue
		}

		var msg ChromeMessage
		if err := json.Unmarshal(msgBytes, &msg); err != nil {
			log.Printf("Failed to unmarshal message: %v", err)
			continue
		}

		if msg.Type == "JOB_RESPONSE" {
			log.Printf("Job response received. URL=%s, Status=%s", msg.URL, msg.Status)
			// Write response to file for CLI
			writeJobResponse(msg)
			// Non-blocking dispatch to MCP channel
			select {
			case pendingResponseChan <- msg:
			default:
			}
		} else if msg.Type == "TRIGGER_VPROXY_SYNC" {
			triggerVproxyScan()
		}
	}
}

// Memory Job Dispatcher directly sends payload to Chrome via Native Pipe
func dispatchJobToBrowser(action, targetURL string, extra ...map[string]string) (ChromeMessage, error) {
	tokenLock.RLock()
	currentValidToken := validToken
	tokenLock.RUnlock()

	jobPayload := map[string]string{
		"type":   "JOB_REQUEST",
		"token":  currentValidToken,
		"action": action,
		"url":    targetURL,
	}
	if len(extra) > 0 && extra[0] != nil {
		for k, v := range extra[0] {
			jobPayload[k] = v
		}
	}

	payloadBytes, err := json.Marshal(jobPayload)
	if err != nil {
		return ChromeMessage{}, err
	}

	log.Printf("Dispatching in-memory job to Chrome: Action=%s, URL=%s", action, targetURL)
	sendSystemLog("info", "Executing memory MCP job. Action: %s, URL: %s", action, targetURL)

	// Drain any stale messages from pendingResponseChan before sending new job
	for len(pendingResponseChan) > 0 {
		select {
		case <-pendingResponseChan:
		default:
		}
	}

	if err := writeMessage(os.Stdout, payloadBytes); err != nil {
		return ChromeMessage{}, fmt.Errorf("failed to write message to Chrome pipe: %v", err)
	}

	// Wait for response on internal channel with 15s timeout
	select {
	case res := <-pendingResponseChan:
		return res, nil
	case <-time.After(15 * time.Second):
		return ChromeMessage{}, fmt.Errorf("timeout waiting for Chrome extension execution")
	}
}

// Embedded Streamable HTTP MCP Server (/mcp)
func startEmbeddedMCPServer(port int) {
	http.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")

		if r.Method == "OPTIONS" {
			return
		}

		// Check Token authentication if validToken is locked in memory
		currentValidToken := validToken
		if currentValidToken != "" {
			authHeader := r.Header.Get("Authorization")
			tokenParam := r.URL.Query().Get("token")
			providedToken := ""

			if strings.HasPrefix(authHeader, "Bearer ") {
				providedToken = strings.TrimPrefix(authHeader, "Bearer ")
			} else if tokenParam != "" {
				providedToken = tokenParam
			}

			if providedToken != currentValidToken {
				http.Error(w, `{"error":"Unauthorized: Invalid Token"}`, http.StatusUnauthorized)
				return
			}
		}

		if r.Method == "POST" {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}

			resp := processJSONRPC(body)
			if resp != nil {
				w.Header().Set("Content-Type", "application/json")
				w.Write(resp)
			}
			return
		}

		if r.Method == "GET" {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Connection", "keep-alive")

			flusher, ok := w.(http.Flusher)
			if !ok {
				http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
				return
			}

			fmt.Fprintf(w, "event: endpoint\ndata: /mcp\n\n")
			flusher.Flush()
			select {}
		}
	})

	http.HandleFunc("/proxy.pac", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-ns-proxy-autoconfig")
		w.Header().Set("Access-Control-Allow-Origin", "*")

		homeDir, _ := os.UserHomeDir()
		vproxyCfgPath := filepath.Join(homeDir, ".vproxy", "config.json")

		defaultUpstream := "SOCKS5 192.168.50.31:1080; SOCKS5 192.168.50.189:1080; SOCKS5 127.0.0.1:1080"
		defaultDomains := []string{
			"google.com", "google", "google.dev", "google.com.hk",
			"gstatic.com", "googleapis.com", "googleusercontent.com",
			"withgoogle.com", "gvt1.com", "gvt2.com", "ggpht.com",
			"ai.studio", "deepmind.com", "deepmind.google",
			"openai.com", "chatgpt.com", "oaistatic.com", "oaiusercontent.com",
			"youtube.com", "youtu.be", "ytimg.com", "googlevideo.com",
			"github.com", "githubusercontent.com", "wikipedia.org",
			"live.com", "golang.org", "1e100.net", "gmail.com", "wikimedia.org",
		}

		proxyString := defaultUpstream
		var directDomains []string
		proxyDomains := append([]string{}, defaultDomains...)
		finalAction := ""

		if cfgData, err := os.ReadFile(vproxyCfgPath); err == nil {
			var cfg struct {
				Upstreams []string `json:"upstreams"`
				Rules     []string `json:"rules"`
			}
			if err := json.Unmarshal(cfgData, &cfg); err == nil {
				// 1. Dynamic Upstreams with active probe & latency-based sorting
				fingerprint := strings.Join(cfg.Upstreams, ",")
				sortedProxies := getCachedOrProbeUpstreams(cfg.Upstreams, fingerprint)
				if sortedProxies != "" {
					proxyString = sortedProxies
				}

				// 2. Dynamic Domain Rules
				// vproxy rules have the form "<domain>,DIRECT|PROXY", "FINAL,DIRECT|PROXY"
				// (catch-all for unmatched traffic), "PROCESS,<name>,PROXY", or "DEFAULT,...".
				// Only domain/IP rules can be translated into PAC conditions.
				for _, rule := range cfg.Rules {
					parts := strings.Split(rule, ",")
					if len(parts) != 2 || strings.HasPrefix(parts[0], "PROCESS") || parts[0] == "DEFAULT" {
						continue
					}
					action := parts[1]
					if strings.EqualFold(parts[0], "FINAL") {
						if action == "DIRECT" || action == "PROXY" {
							finalAction = action
						}
						continue
					}
					switch action {
					case "DIRECT":
						directDomains = append(directDomains, parts[0])
					case "PROXY":
						proxyDomains = append(proxyDomains, parts[0])
					}
				}
			}
		}

		// Escape domain strings for regex
		var directRegexes, proxyRegexes []string
		for _, d := range directDomains {
			escapedDomain := strings.ReplaceAll(d, "\\", "\\\\")
			escapedDomain = strings.ReplaceAll(escapedDomain, ".", "\\.")
			escapedDomain = strings.ReplaceAll(escapedDomain, "/", "\\/")
			directRegexes = append(directRegexes, fmt.Sprintf("        if (/(?:^|\\.)%s$/.test(host)) return \"DIRECT\";", escapedDomain))
		}
		for _, d := range proxyDomains {
			escapedDomain := strings.ReplaceAll(d, "\\", "\\\\")
			escapedDomain = strings.ReplaceAll(escapedDomain, ".", "\\.")
			escapedDomain = strings.ReplaceAll(escapedDomain, "/", "\\/")
			proxyRegexes = append(proxyRegexes, fmt.Sprintf("        if (/(?:^|\\.)%s$/.test(host)) return \"+proxy\";", escapedDomain))
		}

		directBlock := strings.Join(directRegexes, "\n")
		proxyBlock := strings.Join(proxyRegexes, "\n")
		finalLine := ""
		if finalAction == "PROXY" {
			finalLine = `        return "+proxy";`
		}

		pacScript := fmt.Sprintf(`function isPlainHostName(host) {
    return host.indexOf('.') === -1;
}

var FindProxyForURL = function(init, profiles) {
    return function(url, host) {
        "use strict";
        var result = init, scheme = url.substr(0, url.indexOf(":"));
        do {
            result = profiles[result];
            if (typeof result === "function") result = result(url, host, scheme);
        } while (typeof result !== "string" || result.charCodeAt(0) === 43);
        return result;
    };
}("+auto switch", {
    "+auto switch": function(url, host, scheme) {
        "use strict";
        // LAN & Localhost Bypass Rules (Never use proxy for intranet)
        if (!host || isPlainHostName(host) || host === '127.0.0.1' || host === 'localhost' || host === '::1' || /(?:^|\.)(?:local|lan|home\.arpa)$/.test(host)) return "DIRECT";
        if (/^(?:10|127|192\.168|172\.(?:1[6-9]|2[0-9]|3[01]))\./.test(host)) return "DIRECT";

%s
%s
%s
        return "DIRECT";
    },
    "+proxy": function(url, host, scheme) {
        "use strict";
        return "%s";
    }
});`, directBlock, proxyBlock, finalLine, proxyString)

		w.Write([]byte(pacScript))
	})

	http.HandleFunc("/api/upstreams/best", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		if r.Method == "OPTIONS" {
			return
		}
		homeDir, _ := os.UserHomeDir()
		vproxyCfgPath := filepath.Join(homeDir, ".vproxy", "config.json")
		var upstreams []string
		if cfgData, err := os.ReadFile(vproxyCfgPath); err == nil {
			var cfg struct {
				Upstreams []string `json:"upstreams"`
			}
			if err := json.Unmarshal(cfgData, &cfg); err == nil {
				upstreams = cfg.Upstreams
			}
		}
		forceRefresh := r.URL.Query().Get("refresh") == "1" || r.URL.Query().Get("refresh") == "true"
		resp := resolveBestUpstream(upstreams, defaultGoogleProbeURL, forceRefresh)
		_ = json.NewEncoder(w).Encode(resp)
	})

	log.Printf("Embedded Streamable HTTP MCP Server started on http://localhost:%d/mcp", port)
	_ = http.ListenAndServe(fmt.Sprintf(":%d", port), nil)
}

func getToolsList() []MCPTool {
	return []MCPTool{
		{
			Name:        "browser_navigate",
			Description: "Navigate browser to a target URL and return title, inner text, and page metrics.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"url": map[string]interface{}{
						"type":        "string",
						"description": "The web URL to open and scrape",
					},
				},
				"required": []string{"url"},
			},
		},
		{
			Name:        "browser_navigate_back",
			Description: "Go back to the previous page in history on the active browser tab.",
			InputSchema: map[string]interface{}{
				"type":       "object",
				"properties": map[string]interface{}{},
			},
		},
		{
			Name:        "browser_click",
			Description: "Click on an element on the webpage matching the CSS selector or text description.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"url": map[string]interface{}{
						"type":        "string",
						"description": "Target Web URL",
					},
					"selector": map[string]interface{}{
						"type":        "string",
						"description": "CSS selector or element text to click",
					},
					"x_ratio": map[string]interface{}{
						"type":        "number",
						"description": "Optional horizontal click ratio within element bounding box (0.0 to 1.0, default 0.5)",
					},
					"y_ratio": map[string]interface{}{
						"type":        "number",
						"description": "Optional vertical click ratio within element bounding box (0.0 to 1.0, default 0.5)",
					},
				},
				"required": []string{"url", "selector"},
			},
		},
		{
			Name:        "browser_type",
			Description: "Type text into an input field or element matching the CSS selector.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"url": map[string]interface{}{
						"type":        "string",
						"description": "Target Web URL",
					},
					"selector": map[string]interface{}{
						"type":        "string",
						"description": "CSS selector for the input element",
					},
					"text": map[string]interface{}{
						"type":        "string",
						"description": "Text string to type into the field",
					},
				},
				"required": []string{"url", "selector", "text"},
			},
		},
		{
			Name:        "browser_fill_form",
			Description: "Fill out an input form element with a value.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"url": map[string]interface{}{
						"type":        "string",
						"description": "Target Web URL",
					},
					"selector": map[string]interface{}{
						"type":        "string",
						"description": "CSS selector for form input",
					},
					"value": map[string]interface{}{
						"type":        "string",
						"description": "Value to set in the input field",
					},
				},
				"required": []string{"url", "selector", "value"},
			},
		},
		{
			Name:        "browser_select_option",
			Description: "Select an option in a <select> element.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"url": map[string]interface{}{
						"type":        "string",
						"description": "Target Web URL",
					},
					"selector": map[string]interface{}{
						"type":        "string",
						"description": "CSS selector for <select> element",
					},
					"value": map[string]interface{}{
						"type":        "string",
						"description": "Option value or text to select",
					},
				},
				"required": []string{"url", "selector", "value"},
			},
		},
		{
			Name:        "browser_press_key",
			Description: "Send a key press event (e.g. Enter, Tab, Escape, ArrowDown) to an element or page.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"url": map[string]interface{}{
						"type":        "string",
						"description": "Target Web URL",
					},
					"key": map[string]interface{}{
						"type":        "string",
						"description": "Key name to press (Enter, Tab, Escape, etc.)",
					},
					"selector": map[string]interface{}{
						"type":        "string",
						"description": "Optional CSS selector to target before pressing key",
					},
				},
				"required": []string{"url", "key"},
			},
		},
		{
			Name:        "browser_hover",
			Description: "Hover mouse over an element matching the CSS selector.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"url": map[string]interface{}{
						"type":        "string",
						"description": "Target Web URL",
					},
					"selector": map[string]interface{}{
						"type":        "string",
						"description": "CSS selector to hover over",
					},
				},
				"required": []string{"url", "selector"},
			},
		},
		{
			Name:        "browser_snapshot",
			Description: "Get the HTML DOM structure / interactive accessibility tree of the page.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"url": map[string]interface{}{
						"type":        "string",
						"description": "Target Web URL",
					},
					"selector": map[string]interface{}{
						"type":        "string",
						"description": "Optional sub-tree CSS selector",
					},
				},
				"required": []string{"url"},
			},
		},
		{
			Name:        "browser_evaluate",
			Description: "Evaluate a custom JavaScript expression in the web page context and return the result.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"url": map[string]interface{}{
						"type":        "string",
						"description": "Target Web URL",
					},
					"expression": map[string]interface{}{
						"type":        "string",
						"description": "JavaScript code string to evaluate",
					},
				},
				"required": []string{"url", "expression"},
			},
		},
		{
			Name:        "browser_get_cookies",
			Description: "Extract authentication cookies from authentic browser session.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"domain": map[string]interface{}{
						"type":        "string",
						"description": "Domain or URL to fetch cookies for",
					},
				},
				"required": []string{"domain"},
			},
		},
		{
			Name:        "browser_take_screenshot",
			Description: "Take a screenshot of a target URL and return it as a native MCP image node (image/png) for low-token Vision AI processing.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"url": map[string]interface{}{
						"type":        "string",
						"description": "Target Web URL to capture screenshot",
					},
				},
				"required": []string{"url"},
			},
		},
		{
			Name:        "browser_get_console_logs",
			Description: "Retrieve browser console logs, warnings, and uncaught exceptions for a target web page via Chrome DevTools Protocol (CDP).",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"url": map[string]interface{}{
						"type":        "string",
						"description": "Target Web URL to inspect console logs",
					},
					"min_level": map[string]interface{}{
						"type":        "string",
						"description": "Optional minimum level to filter ('debug', 'info', 'warn', 'error'). Defaults to 'info'.",
						"enum":        []string{"debug", "info", "warn", "error"},
					},
					"clear": map[string]interface{}{
						"type":        "boolean",
						"description": "Optional flag to clear buffered console logs after retrieval.",
					},
				},
				"required": []string{"url"},
			},
		},
		{
			Name:        "browser_get_network_logs",
			Description: "Retrieve HTTP/HTTPS network request traces, status codes, failed requests, and timing information via Chrome DevTools Protocol (CDP).",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"url": map[string]interface{}{
						"type":        "string",
						"description": "Target Web URL to inspect network traces",
					},
					"filter_type": map[string]interface{}{
						"type":        "string",
						"description": "Optional filter for resource type ('all', 'xhr', 'fetch', 'document', 'script', 'stylesheet', 'image'). Defaults to 'all'.",
					},
					"include_har": map[string]interface{}{
						"type":        "boolean",
						"description": "Optional flag to export standard HAR 1.2 format JSON.",
					},
					"clear": map[string]interface{}{
						"type":        "boolean",
						"description": "Optional flag to clear buffered network traces after retrieval.",
					},
				},
				"required": []string{"url"},
			},
		},
		{
			Name:        "browser_upload_file",
			Description: "Set a local file on a <input type=\"file\"> element matching the CSS selector via Chrome DevTools Protocol (CDP).",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"url": map[string]interface{}{
						"type":        "string",
						"description": "Target Web URL",
					},
					"selector": map[string]interface{}{
						"type":        "string",
						"description": "CSS selector for the <input type=\"file\"> element",
					},
					"file_path": map[string]interface{}{
						"type":        "string",
						"description": "Absolute local path of the file to upload",
					},
				},
				"required": []string{"url", "selector", "file_path"},
			},
		},
		{
			Name:        "proxy_list_profiles",
			Description: "List all configured Chrome proxy profiles and the currently active profile ID.",
			InputSchema: map[string]interface{}{
				"type":       "object",
				"properties": map[string]interface{}{},
			},
		},
		{
			Name:        "proxy_switch_profile",
			Description: "Switch the active Chrome proxy profile by profile_id and apply its proxy settings immediately.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"profile_id": map[string]interface{}{
						"type":        "string",
						"description": "Target proxy profile ID (e.g., 'direct', 'system', 'vproxy_pac_default')",
					},
				},
				"required": []string{"profile_id"},
			},
		},
		{
			Name:        "proxy_probe_upstreams",
			Description: "Concurrently probe configured proxy upstreams using a two-stage check (L4 handshake + L7 Google status generate_204) and return per-node reachability, actual latency_ms, and latency-sorted PAC directive.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"upstreams": map[string]interface{}{
						"type": "array",
						"items": map[string]interface{}{
							"type": "string",
						},
						"description": "Optional list of upstream URLs (e.g. ['socks5://192.168.50.31:1080']) to probe instead of ~/.vproxy/config.json",
					},
					"probe_url": map[string]interface{}{
						"type":        "string",
						"description": "Optional target URL to probe through each proxy. Defaults to https://www.google.com/generate_204",
					},
					"timeout_ms": map[string]interface{}{
						"type":        "integer",
						"description": "Optional per-upstream timeout in milliseconds (200..10000, default 3000)",
					},
				},
			},
		},
		{
			Name:        "extension_get_settings",
			Description: "Read the extension's current non-secret configuration and privacy toggle states (excluding api_token).",
			InputSchema: map[string]interface{}{
				"type":       "object",
				"properties": map[string]interface{}{},
			},
		},
		{
			Name:        "extension_update_settings",
			Description: "Update allowed extension settings (notify_enabled, site_rules, request_headers). Sensitive privacy/auth keys (allow_cookie_extraction, allow_cdp_debugger, api_token) are strictly rejected.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"notify_enabled": map[string]interface{}{
						"type":        "boolean",
						"description": "Enable or disable desktop/badge notifications",
					},
					"site_rules": map[string]interface{}{
						"type":        "object",
						"description": "Per-host site rules map",
					},
					"request_headers": map[string]interface{}{
						"type":        "object",
						"description": "DeclarativeNetRequest header injection config ({ enabled, rules })",
					},
				},
			},
		},
	}
}

// validateUploadFilePath ensures the target file exists, is a regular file,
// is an absolute path, and does not point to sensitive credentials or system paths.
func validateUploadFilePath(filePath string) (string, error) {
	trimmed := strings.TrimSpace(filePath)
	if trimmed == "" {
		return "", fmt.Errorf("missing 'file_path' argument")
	}
	if !filepath.IsAbs(trimmed) {
		return "", fmt.Errorf("file_path must be an absolute path: %s", trimmed)
	}
	cleaned := filepath.Clean(trimmed)
	resolved, err := filepath.EvalSymlinks(cleaned)
	if err != nil {
		return "", fmt.Errorf("invalid or inaccessible file_path %q: %w", cleaned, err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", fmt.Errorf("cannot access file_path %q: %w", resolved, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("file_path must point to a regular file: %s", resolved)
	}

	slashPath := strings.ToLower(filepath.ToSlash(resolved))
	blockedPrefixes := []string{"/etc/shadow", "/etc/passwd", "/etc/sudoers", "/proc/", "/sys/"}
	for _, prefix := range blockedPrefixes {
		if slashPath == prefix || strings.HasPrefix(slashPath, prefix) {
			return "", fmt.Errorf("access denied for sensitive system path: %s", resolved)
		}
	}

	blockedSegments := map[string]bool{
		".ssh": true, ".gnupg": true, ".aws": true, ".kube": true, ".docker": true, ".azure": true,
	}
	for _, seg := range strings.Split(slashPath, "/") {
		if blockedSegments[seg] {
			return "", fmt.Errorf("access denied for sensitive directory %q in path: %s", seg, resolved)
		}
	}
	if strings.Contains(slashPath, "/.config/gcloud/") || strings.HasSuffix(slashPath, "/.config/gcloud") {
		return "", fmt.Errorf("access denied for sensitive gcloud config path: %s", resolved)
	}

	base := strings.ToLower(filepath.Base(resolved))
	blockedNames := map[string]bool{
		".env": true, ".env.local": true, ".env.production": true,
		".netrc": true, ".npmrc": true, ".pypirc": true,
		"id_rsa": true, "id_ed25519": true, "credentials": true, "secrets.json": true,
	}
	if blockedNames[base] || strings.HasPrefix(base, ".env.") {
		return "", fmt.Errorf("access denied for sensitive file %q", base)
	}

	return resolved, nil
}

func handleCallTool(params CallToolParams) (interface{}, error) {
	strArg := func(k string) string {
		if v, ok := params.Arguments[k].(string); ok {
			return v
		}
		return ""
	}

	makeRes := func(data string) (interface{}, error) {
		return map[string]interface{}{
			"content": []map[string]interface{}{
				{
					"type": "text",
					"text": data,
				},
			},
		}, nil
	}

	switch params.Name {
	case "browser_navigate":
		targetURL := strArg("url")
		if targetURL == "" {
			return nil, fmt.Errorf("missing 'url' argument")
		}
		resMsg, err := dispatchJobToBrowser("OPEN_AND_AUTOMATE", targetURL)
		if err != nil {
			return nil, err
		}
		return makeRes(resMsg.Data)

	case "browser_navigate_back":
		resMsg, err := dispatchJobToBrowser("NAVIGATE_BACK", "")
		if err != nil {
			return nil, err
		}
		return makeRes(resMsg.Data)

	case "browser_click":
		url := strArg("url")
		selector := strArg("selector")
		if url == "" || selector == "" {
			return nil, fmt.Errorf("missing 'url' or 'selector' argument")
		}
		extra := map[string]string{"selector": selector}
		if xr, ok := params.Arguments["x_ratio"].(float64); ok {
			extra["x_ratio"] = fmt.Sprintf("%g", xr)
		}
		if yr, ok := params.Arguments["y_ratio"].(float64); ok {
			extra["y_ratio"] = fmt.Sprintf("%g", yr)
		}
		resMsg, err := dispatchJobToBrowser("CLICK_ELEMENT", url, extra)
		if err != nil {
			return nil, err
		}
		return makeRes(resMsg.Data)

	case "browser_type":
		url := strArg("url")
		selector := strArg("selector")
		text := strArg("text")
		if url == "" || selector == "" {
			return nil, fmt.Errorf("missing 'url' or 'selector' argument")
		}
		resMsg, err := dispatchJobToBrowser("TYPE_TEXT", url, map[string]string{"selector": selector, "text": text})
		if err != nil {
			return nil, err
		}
		return makeRes(resMsg.Data)

	case "browser_fill_form":
		url := strArg("url")
		selector := strArg("selector")
		value := strArg("value")
		if url == "" || selector == "" {
			return nil, fmt.Errorf("missing 'url' or 'selector' argument")
		}
		resMsg, err := dispatchJobToBrowser("FILL_FORM", url, map[string]string{"selector": selector, "value": value})
		if err != nil {
			return nil, err
		}
		return makeRes(resMsg.Data)

	case "browser_select_option":
		url := strArg("url")
		selector := strArg("selector")
		value := strArg("value")
		if url == "" || selector == "" {
			return nil, fmt.Errorf("missing 'url' or 'selector' argument")
		}
		resMsg, err := dispatchJobToBrowser("SELECT_OPTION", url, map[string]string{"selector": selector, "value": value})
		if err != nil {
			return nil, err
		}
		return makeRes(resMsg.Data)

	case "browser_press_key":
		url := strArg("url")
		key := strArg("key")
		selector := strArg("selector")
		if url == "" || key == "" {
			return nil, fmt.Errorf("missing 'url' or 'key' argument")
		}
		resMsg, err := dispatchJobToBrowser("PRESS_KEY", url, map[string]string{"key": key, "selector": selector})
		if err != nil {
			return nil, err
		}
		return makeRes(resMsg.Data)

	case "browser_hover":
		url := strArg("url")
		selector := strArg("selector")
		if url == "" || selector == "" {
			return nil, fmt.Errorf("missing 'url' or 'selector' argument")
		}
		resMsg, err := dispatchJobToBrowser("HOVER_ELEMENT", url, map[string]string{"selector": selector})
		if err != nil {
			return nil, err
		}
		return makeRes(resMsg.Data)

	case "browser_snapshot":
		url := strArg("url")
		selector := strArg("selector")
		if url == "" {
			return nil, fmt.Errorf("missing 'url' argument")
		}
		resMsg, err := dispatchJobToBrowser("GET_SNAPSHOT", url, map[string]string{"selector": selector})
		if err != nil {
			return nil, err
		}
		return makeRes(resMsg.Data)

	case "browser_evaluate":
		url := strArg("url")
		expr := strArg("expression")
		if url == "" || expr == "" {
			return nil, fmt.Errorf("missing 'url' or 'expression' argument")
		}
		resMsg, err := dispatchJobToBrowser("EVALUATE_JS", url, map[string]string{"expression": expr})
		if err != nil {
			return nil, err
		}
		return makeRes(resMsg.Data)

	case "browser_get_cookies":
		domain := strArg("domain")
		if domain == "" {
			return nil, fmt.Errorf("missing 'domain' argument")
		}
		resMsg, err := dispatchJobToBrowser("GET_COOKIES", domain)
		if err != nil {
			return nil, err
		}
		return makeRes(resMsg.Data)

	case "browser_take_screenshot":
		targetURL := strArg("url")
		if targetURL == "" {
			return nil, fmt.Errorf("missing 'url' argument")
		}
		resMsg, err := dispatchJobToBrowser("TAKE_SCREENSHOT", targetURL)
		if err != nil {
			return nil, err
		}
		return makeRes(resMsg.Data)

	case "browser_get_console_logs":
		targetURL := strArg("url")
		if targetURL == "" {
			return nil, fmt.Errorf("missing 'url' argument")
		}
		extra := map[string]string{
			"min_level": strArg("min_level"),
		}
		if clearVal, ok := params.Arguments["clear"].(bool); ok && clearVal {
			extra["clear"] = "true"
		}
		resMsg, err := dispatchJobToBrowser("GET_CONSOLE_LOGS", targetURL, extra)
		if err != nil {
			return nil, err
		}
		return makeRes(resMsg.Data)

	case "browser_get_network_logs":
		targetURL := strArg("url")
		if targetURL == "" {
			return nil, fmt.Errorf("missing 'url' argument")
		}
		extra := map[string]string{
			"filter_type": strArg("filter_type"),
		}
		if harVal, ok := params.Arguments["include_har"].(bool); ok && harVal {
			extra["include_har"] = "true"
		}
		if clearVal, ok := params.Arguments["clear"].(bool); ok && clearVal {
			extra["clear"] = "true"
		}
		resMsg, err := dispatchJobToBrowser("GET_NETWORK_LOGS", targetURL, extra)
		if err != nil {
			return nil, err
		}
		return makeRes(resMsg.Data)

	case "browser_upload_file":
		targetURL := strArg("url")
		selector := strArg("selector")
		filePath := strArg("file_path")
		if targetURL == "" || selector == "" || filePath == "" {
			return nil, fmt.Errorf("missing 'url', 'selector', or 'file_path' argument")
		}
		safePath, err := validateUploadFilePath(filePath)
		if err != nil {
			return nil, err
		}
		resMsg, err := dispatchJobToBrowser("UPLOAD_FILE", targetURL, map[string]string{
			"selector":  selector,
			"file_path": safePath,
		})
		if err != nil {
			return nil, err
		}
		return makeRes(resMsg.Data)

	case "proxy_list_profiles":
		resMsg, err := dispatchJobToBrowser("PROXY_LIST_PROFILES", "")
		if err != nil {
			return nil, err
		}
		return makeRes(resMsg.Data)

	case "proxy_switch_profile":
		profileID := strings.TrimSpace(strArg("profile_id"))
		if profileID == "" {
			return nil, fmt.Errorf("missing 'profile_id' argument")
		}
		resMsg, err := dispatchJobToBrowser("PROXY_SWITCH_PROFILE", "", map[string]string{"profile_id": profileID})
		if err != nil {
			return nil, err
		}
		return makeRes(resMsg.Data)

	case "proxy_probe_upstreams":
		var upstreams []string
		source := "~/.vproxy/config.json"
		customUpstreams := false
		if rawList, ok := params.Arguments["upstreams"].([]interface{}); ok && len(rawList) > 0 {
			customUpstreams = true
			source = "arguments"
			for _, item := range rawList {
				if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
					upstreams = append(upstreams, strings.TrimSpace(s))
				}
			}
		} else {
			homeDir, _ := os.UserHomeDir()
			vproxyCfgPath := filepath.Join(homeDir, ".vproxy", "config.json")
			if cfgData, err := os.ReadFile(vproxyCfgPath); err == nil {
				var cfg struct {
					Upstreams []string `json:"upstreams"`
				}
				if err := json.Unmarshal(cfgData, &cfg); err == nil {
					upstreams = cfg.Upstreams
				}
			}
		}
		probeURL := strings.TrimSpace(strArg("probe_url"))
		if probeURL == "" {
			probeURL = defaultGoogleProbeURL
		}
		timeoutMs := 3000
		if tVal, ok := params.Arguments["timeout_ms"].(float64); ok && tVal > 0 {
			timeoutMs = int(tVal)
			if timeoutMs < 200 {
				timeoutMs = 200
			} else if timeoutMs > 10000 {
				timeoutMs = 10000
			}
		}
		results, pacStr := probeAllUpstreamsWithURL(upstreams, probeURL, time.Duration(timeoutMs)*time.Millisecond)
		if !customUpstreams && probeURL == defaultGoogleProbeURL && pacStr != "" {
			upstreamCacheMu.Lock()
			cachedUpstreamResult = pacStr
			cachedUpstreamFingerprint = strings.Join(upstreams, ",")
			cachedUpstreamExpires = time.Now().Add(15 * time.Second)
			upstreamCacheMu.Unlock()
		}
		payload, _ := json.Marshal(map[string]interface{}{
			"source":           source,
			"probe_url":        probeURL,
			"pac_proxy_string": pacStr,
			"results":          results,
		})
		return makeRes(string(payload))

	case "extension_get_settings":
		resMsg, err := dispatchJobToBrowser("EXTENSION_GET_SETTINGS", "")
		if err != nil {
			return nil, err
		}
		return makeRes(resMsg.Data)

	case "extension_update_settings":
		for _, forbidden := range []string{"allow_cookie_extraction", "allow_cdp_debugger", "api_token"} {
			if _, exists := params.Arguments[forbidden]; exists {
				return nil, fmt.Errorf("security policy: '%s' can only be changed by the user in the extension UI", forbidden)
			}
		}
		patch := map[string]interface{}{}
		for _, allowed := range []string{"notify_enabled", "site_rules", "request_headers"} {
			if v, exists := params.Arguments[allowed]; exists {
				patch[allowed] = v
			}
		}
		if len(patch) == 0 {
			return nil, fmt.Errorf("no valid updatable settings provided")
		}
		patchBytes, err := json.Marshal(patch)
		if err != nil {
			return nil, err
		}
		resMsg, err := dispatchJobToBrowser("EXTENSION_UPDATE_SETTINGS", "", map[string]string{"settings_json": string(patchBytes)})
		if err != nil {
			return nil, err
		}
		return makeRes(resMsg.Data)

	default:
		return nil, fmt.Errorf("unknown tool: %s", params.Name)
	}
}

func processJSONRPC(reqBytes []byte) []byte {
	var req JSONRPCRequest
	if err := json.Unmarshal(reqBytes, &req); err != nil {
		errResp, _ := json.Marshal(JSONRPCResponse{
			JSONRPC: "2.0",
			Error: map[string]interface{}{
				"code":    -32700,
				"message": "Parse error",
			},
		})
		return errResp
	}

	switch req.Method {
	case "initialize":
		res, _ := json.Marshal(JSONRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]interface{}{
				"protocolVersion": "2024-11-05",
				"capabilities": map[string]interface{}{
					"tools": map[string]interface{}{},
				},
				"serverInfo": map[string]interface{}{
					"name":    "cosmos-embedded-mcp",
					"version": "1.0.0",
				},
			},
		})
		return res

	case "notifications/initialized":
		return nil

	case "tools/list":
		res, _ := json.Marshal(JSONRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]interface{}{
				"tools": getToolsList(),
			},
		})
		return res

	case "tools/call":
		var params CallToolParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			res, _ := json.Marshal(JSONRPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error: map[string]interface{}{
					"code":    -32602,
					"message": "Invalid params",
				},
			})
			return res
		}

		toolRes, err := handleCallTool(params)
		if err != nil {
			res, _ := json.Marshal(JSONRPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error: map[string]interface{}{
					"code":    -32000,
					"message": err.Error(),
				},
			})
			return res
		}

		res, _ := json.Marshal(JSONRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  toolRes,
		})
		return res

	default:
		res, _ := json.Marshal(JSONRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error: map[string]interface{}{
				"code":    -32601,
				"message": "Method not found",
			},
		})
		return res
	}
}

// readMessage reads 4-byte little-endian header indicating payload length
func readMessage(r io.Reader) ([]byte, error) {
	var length uint32
	err := binary.Read(r, binary.LittleEndian, &length)
	if err != nil {
		return nil, err
	}
	buf := make([]byte, length)
	_, err = io.ReadFull(r, buf)
	if err != nil {
		return nil, err
	}
	return buf, nil
}

// writeMessage writes 4-byte little-endian header followed by payload
func writeMessage(w io.Writer, msg []byte) error {
	writeMu.Lock()
	defer writeMu.Unlock()
	length := uint32(len(msg))
	err := binary.Write(w, binary.LittleEndian, length)
	if err != nil {
		return err
	}
	_, err = w.Write(msg)
	return err
}

func sendSystemLog(level, format string, args ...interface{}) {
	text := fmt.Sprintf(format, args...)
	msg := map[string]string{
		"type":    "LOG",
		"level":   level,
		"message": text,
	}
	bytes, _ := json.Marshal(msg)
	_ = writeMessage(os.Stdout, bytes)
}

func startHeartbeat() {
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	heartbeatMsg := []byte(`{"type":"HEARTBEAT_KEEP_ALIVE"}`)
	for range ticker.C {
		_ = writeMessage(os.Stdout, heartbeatMsg)
	}
}

func startFilePolling() {
	jobPath := filepath.Join(os.TempDir(), "browser_job.json")
	for {
		time.Sleep(1 * time.Second)
		if _, err := os.Stat(jobPath); os.IsNotExist(err) {
			continue
		}
		data, err := os.ReadFile(jobPath)
		if err != nil {
			continue
		}
		_ = os.Remove(jobPath)
		var job Job
		if err := json.Unmarshal(data, &job); err != nil {
			continue
		}
		tokenLock.RLock()
		currentValidToken := validToken
		tokenLock.RUnlock()
		if job.Token != currentValidToken {
			continue
		}
		jobPayload := map[string]string{
			"type":   "JOB_REQUEST",
			"action": job.Action,
			"url":    job.URL,
		}
		payloadBytes, _ := json.Marshal(jobPayload)
		_ = writeMessage(os.Stdout, payloadBytes)
	}
}

func startVproxyPolling() {
	syncPath := filepath.Join(os.TempDir(), "vproxy_sync.json")
	for {
		time.Sleep(1 * time.Second)
		if _, err := os.Stat(syncPath); os.IsNotExist(err) {
			continue
		}
		data, err := os.ReadFile(syncPath)
		if err != nil {
			continue
		}
		_ = os.Remove(syncPath)
		var syncFile VproxySyncFile
		if err := json.Unmarshal(data, &syncFile); err != nil {
			continue
		}
		dispatchVproxySync(syncFile)
	}
}

func triggerVproxyScan() {
	syncPath := filepath.Join(os.TempDir(), "vproxy_sync.json")
	if _, err := os.Stat(syncPath); err == nil {
		data, err := os.ReadFile(syncPath)
		if err == nil {
			var syncFile VproxySyncFile
			if json.Unmarshal(data, &syncFile) == nil {
				dispatchVproxySync(syncFile)
				return
			}
		}
	}
}

func dispatchVproxySync(syncFile VproxySyncFile) {
	syncPayload := map[string]interface{}{
		"type":         "VPROXY_SYNC",
		"profiles":     syncFile.Profiles,
		"autoSelectId": syncFile.AutoSelectID,
	}
	payloadBytes, err := json.Marshal(syncPayload)
	if err == nil {
		_ = writeMessage(os.Stdout, payloadBytes)
	}
}

func writeJobResponse(msg ChromeMessage) {
	resPath := filepath.Join(os.TempDir(), "browser_response.json")
	data, err := json.MarshalIndent(msg, "", "  ")
	if err == nil {
		_ = os.WriteFile(resPath, data, 0666)
	}
}
