package main

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func randomPart(t *testing.T) string {
	t.Helper()
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(raw[:])
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDiscoveryAndBalanceOverStdio(t *testing.T) {
	id := "pc_" + randomPart(t)
	token := "scpat1." + id + "." + randomPart(t)
	if !matchesConnection(token, id) || matchesConnection(token, "pc_"+randomPart(t)) {
		t.Fatal("credential binding")
	}
	c := newClient(id, func(key string) (string, error) {
		if key != id {
			return "", errors.New("wrong connection")
		}
		return token, nil
	})
	const version = "2025-11-25"
	var mu sync.Mutex
	calls := map[string]int{}
	c.http.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(req.Body)
		var m struct {
			request
			Params struct {
				Name string         `json:"name"`
				Args map[string]any `json:"arguments"`
			} `json:"params"`
		}
		if err := json.Unmarshal(b, &m); err != nil {
			return nil, err
		}
		if req.URL.String() != endpoint || req.Method != "POST" || req.Header.Get("Authorization") != "Bearer "+token || req.Header.Get("Accept") != "application/json, text/event-stream" {
			t.Error("unexpected request endpoint or headers")
		}
		if m.Method != "initialize" && req.Header.Get("MCP-Protocol-Version") != version {
			t.Error("missing negotiated version")
		}
		callsKey := m.Method + m.Params.Name
		mu.Lock()
		calls[callsKey]++
		mu.Unlock()
		status := 200
		result := map[string]any{}
		switch callsKey {
		case "initialize":
			result["protocolVersion"] = version
		case "notifications/initialized":
			status = 202
		case "tools/list":
			result["tools"] = []map[string]string{{"name": "list_connections"}, {"name": "execute_operation"}}
		case "tools/calllist_connections":
			result["structuredContent"] = map[string]any{"services": []string{"fixture-mostline"}}
		case "tools/callexecute_operation":
			if m.Params.Args["requestId"] != "test-request-id" {
				t.Error("changed operation ID")
			}
			result["structuredContent"] = map[string]any{"balance_rub": 12, "reserved_rub": 3}
		default:
			t.Errorf("unexpected call: %s", callsKey)
		}
		payload, _ := json.MarshalIndent(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": result}, "", "  ")
		return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(payload))}, nil
	})
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"fixture","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_connections","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"execute_operation","arguments":{"requestId":"test-request-id"}}}`,
	}, "\n")
	var out bytes.Buffer
	if err := serve(strings.NewReader(input), &out, c); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 || len(calls) != 5 || strings.Contains(out.String(), token) {
		t.Fatal("unexpected response count or credential in stdio")
	}
	seen := map[string]bool{}
	for _, line := range lines {
		var r response
		if err := json.Unmarshal([]byte(line), &r); err != nil || len(r.Error) != 0 {
			t.Fatal("invalid stdio response")
		}
		seen[string(r.ID)] = true
		if string(r.ID) == "3" && !bytes.Contains(r.Result, []byte("fixture-mostline")) {
			t.Error("missing catalog")
		}
		if string(r.ID) == "4" && !bytes.Contains(r.Result, []byte(`"balance_rub":12`)) {
			t.Error("missing fixture balance")
		}
	}
	if len(seen) != 4 {
		t.Error("missing response IDs")
	}
	for _, count := range calls {
		if count != 1 {
			t.Error("duplicated a request")
		}
	}
}

func TestRedirectAndUnconfirmedResponses(t *testing.T) {
	id := "pc_" + randomPart(t)
	secret := "scpat1." + id + "." + randomPart(t)
	for _, test := range []struct {
		status int
		body   string
	}{
		{302, ""}, {401, secret}, {503, secret}, {200, `{"jsonrpc":"2.0","id":999,"result":{"balance_rub":999}}`},
	} {
		c := newClient(id, func(string) (string, error) { return secret, nil })
		count := 0
		c.http.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
			count++
			if r.URL.String() != endpoint {
				t.Error("followed redirect")
			}
			return &http.Response{StatusCode: test.status, Header: http.Header{"Content-Type": []string{"application/json"}, "Location": []string{"https://invalid.example/elsewhere"}}, Body: io.NopCloser(strings.NewReader(test.body))}, nil
		})
		var out bytes.Buffer
		if err := serve(strings.NewReader(`{"jsonrpc":"2.0","id":5,"method":"tools/call"}`), &out, c); err != nil {
			t.Fatal(err)
		}
		if count != 1 || !strings.Contains(out.String(), `"error"`) || strings.Contains(out.String(), secret) || strings.Contains(out.String(), "999") {
			t.Fatal("unsafe error handling")
		}
	}
}

func TestInstallManifestAndRotation(t *testing.T) {
	id := "pc_" + randomPart(t)
	dir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	reg, err := preparePlugin(dir, exe, id)
	if err != nil {
		t.Fatal(err)
	}
	again, err := preparePlugin(dir, exe, id)
	if err != nil || again != reg {
		t.Fatal("rotation changed source")
	}
	other, err := preparePlugin(dir, exe, "pc_"+randomPart(t))
	if err != nil || reg.PluginID == other.PluginID {
		t.Fatal("connection collision")
	}
	raw, err := os.ReadFile(filepath.Join(reg.PluginDir, "kimi.plugin.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Servers map[string]struct {
			Command string
			Args    []string
		} `json:"mcpServers"`
	}
	if err = json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	server := m.Servers[reg.PluginID]
	if len(m.Servers) != 1 || server.Command != "./"+programName() || strings.Join(server.Args, " ") != "serve "+id || bytes.Contains(raw, []byte("scpat1.")) {
		t.Fatal("unexpected plugin manifest")
	}
	if err = os.WriteFile(filepath.Join(reg.PluginDir, "setup.sh"), []byte("# fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = preparePlugin(dir, exe, id); err == nil {
		t.Fatal("accepted modified personal plugin")
	}
}

func TestRegisterWithWork(t *testing.T) {
	daimon := os.Getenv("SWORNCARD_TEST_DAIMON")
	if daimon == "" {
		t.Skip("Kimi Work app is not present in this test environment")
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, programName())
	compiler := filepath.Join(runtime.GOROOT(), "bin", "go")
	if runtime.GOOS == "windows" {
		compiler += ".exe"
	}
	if out, err := exec.Command(compiler, "build", "-trimpath", "-buildvcs=false", "-o", exe, ".").CombinedOutput(); err != nil {
		t.Fatalf("build native client: %s", out)
	}
	id := "pc_" + randomPart(t)
	reg, err := preparePlugin(dir, exe, id)
	if err != nil {
		t.Fatal(err)
	}
	validator := filepath.Join(daimon, "assets", "builtin-skills", "plugin-builder", "scripts", "validate_plugin.py")
	python := os.Getenv("SWORNCARD_TEST_PYTHON")
	if python == "" {
		python = "python3"
	}
	if out, err := exec.Command(python, "-B", validator, reg.PluginDir).CombinedOutput(); err != nil {
		t.Fatalf("Work validator: %s", out)
	}
	cli := filepath.Join(daimon, "dist", "src", "runner", "cli.js")
	for _, action := range []string{"register-personal", "install"} {
		share := filepath.Join(dir, action)
		if err := os.Mkdir(share, 0700); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("node", cli, "kimi-plugin", action, reg.PluginDir, "--share-dir", share, "--json")
		cmd.Dir = dir
		var env []string
		for _, entry := range os.Environ() {
			key, _, _ := strings.Cut(strings.ToUpper(entry), "=")
			if key == "HOME" || key == "USERPROFILE" || strings.HasPrefix(key, "KIMI_") || strings.HasPrefix(key, "DAIMON_") {
				continue
			}
			env = append(env, entry)
		}
		cmd.Env = append(env, "HOME="+dir, "USERPROFILE="+dir, "KIMI_SHARE_DIR="+share, "KIMI_CODE_HOME="+filepath.Join(dir, "code"))
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("vendor %s failed: %v", action, err)
		}
		at := bytes.IndexByte(out, '{')
		var r struct {
			OK               bool
			ID, Link, Status string
			Installed        bool
			Plugin           struct {
				ID                    string
				Root                  string
				Enabled               bool
				EnabledMCPServerCount int
			}
		}
		if at < 0 || json.Unmarshal(out[at:], &r) != nil || !r.OK {
			t.Fatalf("unexpected vendor result for %s", action)
		}
		if action == "register-personal" && (r.ID != reg.PluginID || r.Link != "kimi-work://plugin?id="+reg.PluginID || r.Status != "not_installed") {
			t.Fatal("no installable card")
		}
		if action == "install" && (!r.Installed || r.Plugin.ID != reg.PluginID || !r.Plugin.Enabled || r.Plugin.EnabledMCPServerCount != 1) {
			t.Fatalf("unexpected local installation: installed=%v id=%q wanted=%q enabled=%v count=%d", r.Installed, r.Plugin.ID, reg.PluginID, r.Plugin.Enabled, r.Plugin.EnabledMCPServerCount)
		}
		if action == "install" {
			installed := exec.Command(filepath.Join(r.Plugin.Root, programName()), "serve", id)
			installed.Stdin = strings.NewReader(`{"jsonrpc":"2.0","id":5,"method":"ping"}` + "\n")
			reply, err := installed.Output()
			if err != nil || !bytes.Contains(reply, []byte("SwornCard credential unavailable")) {
				t.Fatal("the Work-managed native executable did not serve its stdio transport")
			}
		}
		t.Log(fmt.Sprintf("Kimi Work %s passed", action))
	}
}
