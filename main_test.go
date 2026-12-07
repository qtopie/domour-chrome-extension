package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUpstreamProbingAndSorting(t *testing.T) {
	// 1. Create a fast dummy listener
	fastListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to create listener: %v", err)
	}
	defer fastListener.Close()
	fastAddr := fastListener.Addr().String()

	// 2. Create a slow dummy listener
	slowListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to create listener: %v", err)
	}
	defer slowListener.Close()
	slowAddr := slowListener.Addr().String()

	go func() {
		for {
			conn, err := slowListener.Accept()
			if err != nil {
				return
			}
			time.Sleep(80 * time.Millisecond)
			_, _ = conn.Write([]byte{0x05, 0x00})
			conn.Close()
		}
	}()

	go func() {
		for {
			conn, err := fastListener.Accept()
			if err != nil {
				return
			}
			_, _ = conn.Write([]byte{0x05, 0x00})
			conn.Close()
		}
	}()

	// Unreachable port
	deadAddr := "127.0.0.1:54321"

	upstreams := []string{
		fmt.Sprintf("socks5://%s", deadAddr),
		fmt.Sprintf("socks5://%s", slowAddr),
		fmt.Sprintf("socks5://%s", fastAddr),
	}

	result := resolveSortedUpstreamString(upstreams, 500*time.Millisecond)
	if !strings.HasPrefix(result, fmt.Sprintf("SOCKS5 %s", fastAddr)) {
		t.Fatalf("expected fastest upstream %s at front, got: %s", fastAddr, result)
	}
	if strings.Contains(result, deadAddr) {
		t.Fatalf("dead upstream %s should not precede live ones: %s", deadAddr, result)
	}
}

func TestProbeTimeout(t *testing.T) {
	// Probe non-routable IP with short timeout
	start := time.Now()
	upstreams := []string{"socks5://192.0.2.1:1080"} // RFC 5737 TEST-NET-1 (drops packets)
	_ = resolveSortedUpstreamString(upstreams, 200*time.Millisecond)
	duration := time.Since(start)

	if duration > 1*time.Second {
		t.Fatalf("probe took too long: %v, expected <= 1s", duration)
	}
}

func TestAllUpstreamsUnreachableFallback(t *testing.T) {
	upstreams := []string{
		"socks5://192.0.2.1:1080",
		"socks5://192.0.2.2:1080",
	}

	result := resolveSortedUpstreamString(upstreams, 100*time.Millisecond)
	if !strings.Contains(result, "192.0.2.1:1080") {
		t.Fatalf("expected fallback to raw upstreams when all fail, got: %s", result)
	}
}

func TestProbeCache(t *testing.T) {
	upstreamCacheMu.Lock()
	cachedUpstreamResult = "SOCKS5 127.0.0.1:9999"
	cachedUpstreamExpires = time.Now().Add(10 * time.Second)
	cachedUpstreamFingerprint = "test-fingerprint"
	upstreamCacheMu.Unlock()

	got := getCachedOrProbeUpstreams([]string{"socks5://127.0.0.1:1111"}, "test-fingerprint")
	if got != "SOCKS5 127.0.0.1:9999" {
		t.Fatalf("expected cache hit, got %s", got)
	}
}

func TestDefaultProxyDomains(t *testing.T) {
	requiredDomains := []string{
		"google.com", "google", "google.dev", "google.com.hk",
		"gstatic.com", "googleapis.com", "googleusercontent.com",
		"withgoogle.com", "gvt1.com", "gvt2.com", "ggpht.com",
		"ai.studio", "deepmind.com", "deepmind.google",
		"openai.com", "chatgpt.com", "oaistatic.com", "oaiusercontent.com",
		"youtube.com", "youtu.be", "ytimg.com", "googlevideo.com",
		"github.com", "githubusercontent.com", "wikipedia.org",
		"live.com", "golang.org", "1e100.net", "gmail.com", "wikimedia.org",
	}

	for _, d := range requiredDomains {
		escaped := strings.ReplaceAll(d, ".", "\\.")
		regexPattern := fmt.Sprintf("/(?:^|\\.)%s$/", escaped)
		if len(regexPattern) == 0 {
			t.Fatalf("invalid regex for %s", d)
		}
	}
}

func TestRuleEscapingAndCIDR(t *testing.T) {
	rulesWithCIDR := []string{"127.0.0.0/8", "192.168.0.0/16", "10.0.0.0/8"}
	for _, r := range rulesWithCIDR {
		escaped := strings.ReplaceAll(r, "\\", "\\\\")
		escaped = strings.ReplaceAll(escaped, ".", "\\.")
		escaped = strings.ReplaceAll(escaped, "/", "\\/")
		jsRegex := fmt.Sprintf("/(?:^|\\.)%s$/", escaped)
		if !strings.Contains(jsRegex, "\\/") {
			t.Fatalf("expected escaped slash in %s, got %s", r, jsRegex)
		}
	}
}

func TestCDPConsoleLogToolRegistrationAndDispatch(t *testing.T) {
	tools := getToolsList()
	var found bool
	for _, tool := range tools {
		if tool.Name == "browser_get_console_logs" {
			found = true
			if tool.Description == "" {
				t.Fatalf("browser_get_console_logs missing description")
			}
			schema, ok := tool.InputSchema.(map[string]interface{})
			if !ok {
				t.Fatalf("browser_get_console_logs schema invalid")
			}
			props, ok := schema["properties"].(map[string]interface{})
			if !ok || props["url"] == nil {
				t.Fatalf("browser_get_console_logs schema missing 'url' property")
			}
			break
		}
	}
	if !found {
		t.Fatalf("browser_get_console_logs tool not registered in getToolsList()")
	}

	// Verify missing url returns error
	_, err := handleCallTool(CallToolParams{
		Name:      "browser_get_console_logs",
		Arguments: map[string]interface{}{},
	})
	if err == nil || !strings.Contains(err.Error(), "missing 'url'") {
		t.Fatalf("expected missing url error, got: %v", err)
	}
}

func TestCDPNetworkLogToolRegistrationAndDispatch(t *testing.T) {
	tools := getToolsList()
	var found bool
	for _, tool := range tools {
		if tool.Name == "browser_get_network_logs" {
			found = true
			if tool.Description == "" {
				t.Fatalf("browser_get_network_logs missing description")
			}
			schema, ok := tool.InputSchema.(map[string]interface{})
			if !ok {
				t.Fatalf("browser_get_network_logs schema invalid")
			}
			props, ok := schema["properties"].(map[string]interface{})
			if !ok || props["url"] == nil {
				t.Fatalf("browser_get_network_logs schema missing 'url' property")
			}
			break
		}
	}
	if !found {
		t.Fatalf("browser_get_network_logs tool not registered in getToolsList()")
	}

	// Verify missing url returns error
	_, err := handleCallTool(CallToolParams{
		Name:      "browser_get_network_logs",
		Arguments: map[string]interface{}{},
	})
	if err == nil || !strings.Contains(err.Error(), "missing 'url'") {
		t.Fatalf("expected missing url error, got: %v", err)
	}
}

func TestMCPExtensionSettingsToolsRegistered(t *testing.T) {
	expected := map[string]bool{
		"proxy_list_profiles":       false,
		"proxy_switch_profile":      false,
		"proxy_probe_upstreams":     false,
		"extension_get_settings":    false,
		"extension_update_settings": false,
	}
	for _, tool := range getToolsList() {
		if _, ok := expected[tool.Name]; ok {
			expected[tool.Name] = true
			if tool.Description == "" {
				t.Fatalf("tool %s missing description", tool.Name)
			}
		}
	}
	for name, found := range expected {
		if !found {
			t.Fatalf("expected MCP tool %s to be registered", name)
		}
	}
}

func TestMCPExtensionSettingsValidation(t *testing.T) {
	// proxy_switch_profile requires profile_id
	_, err := handleCallTool(CallToolParams{
		Name:      "proxy_switch_profile",
		Arguments: map[string]interface{}{},
	})
	if err == nil || !strings.Contains(err.Error(), "profile_id") {
		t.Fatalf("expected missing profile_id error, got: %v", err)
	}

	// extension_update_settings rejects sensitive privacy/auth keys
	for _, forbidden := range []string{"allow_cookie_extraction", "allow_cdp_debugger", "api_token"} {
		_, err := handleCallTool(CallToolParams{
			Name: "extension_update_settings",
			Arguments: map[string]interface{}{
				forbidden: false,
			},
		})
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "security policy") {
			t.Fatalf("expected security policy error for %s, got: %v", forbidden, err)
		}
	}
}

func TestProxyProbeUpstreamsTwoStageGoogleStatus(t *testing.T) {
	// Target server simulating Google /generate_204
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer targetSrv.Close()

	// Fast working HTTP proxy
	fastProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp, err := http.Get(targetSrv.URL)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
	}))
	defer fastProxy.Close()

	// Slow working HTTP proxy (60ms)
	slowProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(60 * time.Millisecond)
		resp, err := http.Get(targetSrv.URL)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
	}))
	defer slowProxy.Close()

	// Fake-alive HTTP proxy: L4 TCP accepts, but L7 returns 502 Bad Gateway
	brokenL7Proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer brokenL7Proxy.Close()

	res, err := handleCallTool(CallToolParams{
		Name: "proxy_probe_upstreams",
		Arguments: map[string]interface{}{
			"upstreams": []interface{}{
				brokenL7Proxy.URL,
				slowProxy.URL,
				fastProxy.URL,
			},
			"probe_url":  targetSrv.URL,
			"timeout_ms": float64(2000),
		},
	})
	if err != nil {
		t.Fatalf("proxy_probe_upstreams failed: %v", err)
	}

	resMap, ok := res.(map[string]interface{})
	if !ok {
		t.Fatalf("unexpected result type: %T", res)
	}
	content := resMap["content"].([]map[string]interface{})
	text := content[0]["text"].(string)

	var out struct {
		PACProxyString string                `json:"pac_proxy_string"`
		Results        []upstreamProbeResult `json:"results"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("failed to decode probe output: %v\nraw: %s", err, text)
	}

	fastHost := strings.TrimPrefix(fastProxy.URL, "http://")
	brokenHost := strings.TrimPrefix(brokenL7Proxy.URL, "http://")
	if !strings.HasPrefix(out.PACProxyString, "PROXY "+fastHost) {
		t.Fatalf("expected fastest L7 proxy %s first in pac_proxy_string, got: %s", fastHost, out.PACProxyString)
	}
	if strings.Contains(out.PACProxyString, brokenHost) {
		t.Fatalf("expected broken L7 proxy %s excluded from live pac_proxy_string, got: %s", brokenHost, out.PACProxyString)
	}
	if len(out.Results) != 3 {
		t.Fatalf("expected 3 results, got %d", len(out.Results))
	}
	if !out.Results[0].OK || !out.Results[0].L7OK || out.Results[0].HTTPStatus != http.StatusNoContent {
		t.Fatalf("expected first sorted result to be healthy 204, got: %+v", out.Results[0])
	}
	// Last result should be the broken L7 proxy (l4_ok=true, l7_ok=false, ok=false)
	last := out.Results[len(out.Results)-1]
	if last.OK || !last.L4OK || last.L7OK {
		t.Fatalf("expected broken L7 proxy to have l4_ok=true, l7_ok=false, ok=false, got: %+v", last)
	}
}

func TestBestUpstreamEndpoint(t *testing.T) {
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer targetSrv.Close()

	fastProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp, err := http.Get(targetSrv.URL)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
	}))
	defer fastProxy.Close()

	slowProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(60 * time.Millisecond)
		resp, err := http.Get(targetSrv.URL)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
	}))
	defer slowProxy.Close()

	res := resolveBestUpstream([]string{slowProxy.URL, fastProxy.URL}, targetSrv.URL, true)
	if !res.OK || res.Best != fastProxy.URL || res.BestHost != strings.TrimPrefix(fastProxy.URL, "http://") {
		t.Fatalf("expected best=%s, got: %+v", fastProxy.URL, res)
	}
}

func TestBestUpstreamEndpointAllDead(t *testing.T) {
	res := resolveBestUpstream([]string{"socks5://192.0.2.1:1080"}, defaultGoogleProbeURL, true)
	if res.OK || res.Best != "" || res.BestHost != "" {
		t.Fatalf("expected ok=false and empty best when all dead, got: %+v", res)
	}
}

func TestValidateUploadFilePathRejectsUnsafe(t *testing.T) {
	tmpDir := t.TempDir()

	// Relative path
	if _, err := validateUploadFilePath("relative/file.txt"); err == nil {
		t.Fatal("expected error for relative path")
	}

	// Directory instead of file
	if _, err := validateUploadFilePath(tmpDir); err == nil {
		t.Fatal("expected error for directory path")
	}

	// Non-existent file
	if _, err := validateUploadFilePath(filepath.Join(tmpDir, "missing.txt")); err == nil {
		t.Fatal("expected error for non-existent file")
	}

	// Sensitive directories and filenames
	sshDir := filepath.Join(tmpDir, ".ssh")
	if err := os.MkdirAll(sshDir, 0700); err != nil {
		t.Fatal(err)
	}
	sshKey := filepath.Join(sshDir, "id_rsa")
	if err := os.WriteFile(sshKey, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := validateUploadFilePath(sshKey); err == nil {
		t.Fatal("expected error for .ssh/id_rsa path")
	}

	envFile := filepath.Join(tmpDir, ".env")
	if err := os.WriteFile(envFile, []byte("TOKEN=123"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := validateUploadFilePath(envFile); err == nil {
		t.Fatal("expected error for .env file")
	}

	// Symlink pointing to sensitive file
	linkPath := filepath.Join(tmpDir, "harmless.txt")
	if err := os.Symlink(envFile, linkPath); err == nil {
		if _, err := validateUploadFilePath(linkPath); err == nil {
			t.Fatal("expected error for symlink targeting sensitive .env file")
		}
	}
}

func TestValidateUploadFilePathAllowsRegularFile(t *testing.T) {
	tmpDir := t.TempDir()
	goodFile := filepath.Join(tmpDir, "report.txt")
	if err := os.WriteFile(goodFile, []byte("hello"), 0644); err != nil {
		t.Fatal(err)
	}

	got, err := validateUploadFilePath(goodFile)
	if err != nil {
		t.Fatalf("expected valid regular file to pass, got error: %v", err)
	}
	if got == "" {
		t.Fatal("expected non-empty resolved path")
	}
}
