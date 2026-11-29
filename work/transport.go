package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"sync"
	"time"
)

const maxRequest = 16384
const maxResponse = 36*1024*1024 + 16384

type workClient struct {
	id   string
	load func(string) (string, error)
	http *http.Client
}

func newClient(id string, load func(string) (string, error)) *workClient {
	// A PAT is valid for one HTTPS origin. It must never follow a redirect.
	hc := &http.Client{Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &workClient{id, load, hc}
}

type request struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
}

type response struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   json.RawMessage `json:"error"`
}

func failure(id json.RawMessage, code int, message string) []byte {
	data, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": message}})
	return data
}

func (c *workClient) exchange(ctx context.Context, in request, raw []byte, protocol string) ([]byte, string, error) {
	pat, err := c.load(c.id)
	if err != nil || !matchesConnection(pat, c.id) {
		return nil, "", errors.New("SwornCard credential unavailable. Open the Work setup dialog for this connection")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, "", errors.New("cannot prepare the SwornCard request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+pat)
	if protocol != "" && in.Method != "initialize" {
		req.Header.Set("MCP-Protocol-Version", protocol)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, "", errors.New("SwornCard Connect did not confirm the request; use the original operation ID to check its status")
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized {
		return nil, "", errors.New("SwornCard Connect rejected the PAT. Check this connection in the cabinet")
	}
	if res.StatusCode == http.StatusAccepted && len(in.ID) == 0 {
		return nil, "", nil
	}
	if res.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("SwornCard Connect returned HTTP %d; an operation result is unconfirmed", res.StatusCode)
	}
	if len(in.ID) == 0 {
		return nil, "", nil
	}
	kind, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if kind != "application/json" || err != nil {
		return nil, "", errors.New("unexpected response format from SwornCard Connect")
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	if err != nil || len(body) > maxResponse {
		return nil, "", errors.New("incomplete or oversized SwornCard response")
	}
	var reply response
	if json.Unmarshal(body, &reply) != nil || reply.Version != "2.0" || !sameRPCID(reply.ID, in.ID) || (len(reply.Result) == 0) == (len(reply.Error) == 0) {
		return nil, "", errors.New("SwornCard response did not match this request")
	}
	negotiated := ""
	if in.Method == "initialize" && len(reply.Result) > 0 {
		var result struct {
			Protocol string `json:"protocolVersion"`
		}
		if json.Unmarshal(reply.Result, &result) != nil || len(result.Protocol) == 0 || len(result.Protocol) > 64 || strings.ContainsAny(result.Protocol, "\r\n") {
			return nil, "", errors.New("SwornCard Connect did not negotiate an MCP version")
		}
		negotiated = result.Protocol
	}
	var line bytes.Buffer
	if err := json.Compact(&line, body); err != nil {
		return nil, "", errors.New("invalid SwornCard response")
	}
	return line.Bytes(), negotiated, nil
}

func validRPCID(id json.RawMessage) bool {
	if len(id) == 0 {
		return true
	} // notification
	if id[0] == '"' {
		var s string
		return json.Unmarshal(id, &s) == nil && len(s) > 0 && len(s) <= 512
	}
	var n int64
	return id[0] != 'n' && json.Unmarshal(id, &n) == nil
}

func sameRPCID(a, b json.RawMessage) bool {
	if len(a) == 0 || len(b) == 0 || !validRPCID(a) || !validRPCID(b) {
		return false
	}
	if a[0] == '"' && b[0] == '"' {
		var left, right string
		return json.Unmarshal(a, &left) == nil && json.Unmarshal(b, &right) == nil && left == right
	}
	if a[0] == '"' || b[0] == '"' {
		return false
	}
	var left, right int64
	return json.Unmarshal(a, &left) == nil && json.Unmarshal(b, &right) == nil && left == right
}

// Work uses line-delimited stdio. Connect returns stateless JSON over HTTPS.
// Keep the caller's JSON-RPC and operation IDs, including on cancellation.
// Only the explicit user request initiates an operation; there is no HTTP retry.
func serve(input io.Reader, output io.Writer, c *workClient) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var workers sync.WaitGroup
	var writes sync.Mutex
	var writeErr error
	write := func(line []byte) {
		if len(line) == 0 {
			return
		}
		writes.Lock()
		defer writes.Unlock()
		if writeErr != nil {
			return
		}
		_, writeErr = output.Write(append(line, '\n'))
		if writeErr != nil {
			cancel()
		}
	}
	slots := make(chan struct{}, 8)
	protocol := ""
	call := func(msg request, raw []byte, version string) string {
		reply, next, err := c.exchange(ctx, msg, raw, version)
		if err != nil && len(msg.ID) > 0 {
			reply = failure(msg.ID, -32000, err.Error())
		}
		write(reply)
		return next
	}
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), maxRequest+2)
	for scanner.Scan() {
		line := bytes.Clone(scanner.Bytes())
		var msg request
		if len(line) > maxRequest || json.Unmarshal(line, &msg) != nil || msg.Version != "2.0" || msg.Method == "" || !validRPCID(msg.ID) {
			write(failure(nil, -32600, "Invalid JSON-RPC request"))
			continue
		}
		if msg.Method == "initialize" || len(msg.ID) == 0 {
			if version := call(msg, line, protocol); version != "" {
				protocol = version
			}
			continue
		}
		select {
		case slots <- struct{}{}:
			workers.Add(1)
			go func(m request, b []byte, v string) {
				defer workers.Done()
				defer func() { <-slots }()
				call(m, b, v)
			}(msg, line, protocol)
		default:
			write(failure(msg.ID, -32000, "Too many concurrent SwornCard requests"))
		}
	}
	workers.Wait()
	if scanner.Err() != nil {
		return errors.New("invalid or oversized Work input")
	}
	return writeErr
}
