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
			result["structuredContent"] = map[string]any{"profile": "connect-service-catalog/v3", "connectionId": id, "passportState": "enrolled", "outcome": "success", "complete": true,
				"services": []map[string]any{{"serviceId": "svc_fixture0001", "displayName": "Fixture Mostline", "registrationStatus": "active", "ownerLinkState": "active", "canStart": false, "adapterStatus": "available", "supportStatus": "supported", "aliases": []string{}, "operations": []map[string]string{{"operationId": "get_balance"}}}}}
		case "tools/callexecute_operation":
			args, ok := m.Params.Args["arguments"].(map[string]any)
			if !ok || len(args) != 0 || len(m.Params.Args) != 4 || m.Params.Args["serviceId"] != "svc_fixture0001" || m.Params.Args["operationId"] != "get_balance" || m.Params.Args["requestId"] != "494d20b0-db1f-41f9-9e62-68c2b4de2b75" {
				t.Error("changed operation ID")
			}
			result["structuredContent"] = map[string]any{"profile": "connect-operation/v1", "outcome": "allowed", "serviceId": m.Params.Args["serviceId"], "operationId": "get_balance", "requestId": m.Params.Args["requestId"], "data": map[string]string{"balance_rub": "12.00", "reserved_rub": "3.00"}}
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
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"execute_operation","arguments":{"serviceId":"svc_fixture0001","operationId":"get_balance","requestId":"494d20b0-db1f-41f9-9e62-68c2b4de2b75","arguments":{}}}}`,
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
		if string(r.ID) == "3" && !bytes.Contains(r.Result, []byte("svc_fixture0001")) {
			t.Error("missing catalog")
		}
		if string(r.ID) == "4" && !bytes.Contains(r.Result, []byte(`"balance_rub":"12.00"`)) {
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

func TestPATSelectsAndBindsItsConnection(t *testing.T) {
	firstID := "pc_" + randomPart(t)
	secondID := "pc_" + randomPart(t)
	firstPAT := "scpat1." + firstID + "." + randomPart(t)
	secondPAT := "scpat1." + secondID + "." + randomPart(t)

	for _, test := range []struct {
		name, pat, explicit, want string
	}{
		{"first PAT", firstPAT, "", firstID},
		{"second PAT", secondPAT, "", secondID},
		{"repeat first binding", firstPAT, "", firstID},
		{"matching explicit connection", firstPAT, firstID, firstID},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := selectedConnection(test.pat, test.explicit)
			if err != nil || got != test.want {
				t.Fatalf("selected connection = %q, %v; want %q", got, err, test.want)
			}
		})
	}
	if _, err := selectedConnection(firstPAT, secondID); err == nil {
		t.Fatal("accepted a PAT for a different explicit connection")
	}
	for _, malformed := range []string{"", "scpat1." + firstID, "scpat1." + firstID + ".short", "other." + firstID + "." + randomPart(t)} {
		if _, err := selectedConnection(malformed, ""); err == nil {
			t.Fatal("accepted a malformed PAT")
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

func TestRPCIDPreservesTypeAndValue(t *testing.T) {
	if !sameRPCID([]byte(`"A"`), []byte(`"\u0041"`)) || sameRPCID([]byte(`"5"`), []byte("5")) || sameRPCID([]byte("null"), []byte("0")) {
		t.Fatal("invalid response ID comparison")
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
	if err != nil || again != reg || reg.ConnectionID != id {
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
	// Exercise the same Personal registration used by the cabinet command.
	// Only the interactive PAT dialog is outside this disposable profile.
	profile := filepath.Join(dir, "setup-profile")
	if err := os.MkdirAll(filepath.Join(profile, "daimon"), 0700); err != nil {
		t.Fatal(err)
	}
	probe := `import json, os, runpy, sys
entry = runpy.run_path(sys.argv[1])
card = entry["register"](sys.argv[2], {"pluginId": sys.argv[3], "pluginDir": sys.argv[4]}, entry["work_runtime"]())
print(card)`
	script, err := filepath.Abs("setup.py")
	if err != nil {
		t.Fatal(err)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	register := exec.Command(python, "-I", "-B", "-c", probe, script, id, reg.PluginID, reg.PluginDir)
	register.Env = append(os.Environ(), "DAIMON_ADAPTER_PACKAGE_ROOT="+daimon, "KIMI_SHARE_DIR="+profile, "DAIMON_BUNDLE_NODE_BIN="+node, "HOME="+dir, "USERPROFILE="+dir)
	link, err := register.CombinedOutput()
	if err != nil || strings.TrimSpace(string(link)) != "kimi-work://plugin?id="+reg.PluginID {
		t.Fatalf("setup registration did not return the expected card: %s", link)
	}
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
