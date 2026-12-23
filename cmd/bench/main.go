// Command bench benchmarks NeoPush WebSocket concurrency, online push throughput, and p99 latency.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/oatapp/neopush/internal/server"
	"github.com/oatapp/neopush/pkg/protocol"
)

func main() {
	baseURL := flag.String("url", "http://127.0.0.1:8080", "NeoPush public HTTP base URL")
	adminURL := flag.String("admin-url", "http://127.0.0.1:9090", "NeoPush internal admin base URL")
	adminToken := flag.String("admin-token", os.Getenv("NEOPUSH_ADMIN_TOKEN"), "Admin Bearer token for app_id discovery")
	appIDFlag := flag.Int64("app-id", 0, "Explicit 64-bit AppID (skips admin /v1/apps discovery when > 0)")
	appKey := flag.String("app-key", "demo_app_key", "AppKey for HMAC API calls")
	appSecret := flag.String("app-secret", "demo_app_secret_change_me_32bytes", "AppSecret for HMAC API calls")
	conns := flag.Int("conns", 100, "Number of concurrent WebSocket connections")
	pushes := flag.Int("pushes", 200, "Number of QoS 1 test pushes to measure latency")
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	client := &http.Client{Timeout: 10 * time.Second}
	appID := *appIDFlag
	if appID <= 0 {
		var err error
		appID, err = fetchFirstAppID(ctx, client, *adminURL, *adminToken, *appKey)
		if err != nil {
			fmt.Fprintf(os.Stderr, "discover app_id failed: %v\n", err)
			os.Exit(1)
		}
	}

	wsBase := strings.Replace(*baseURL, "https://", "wss://", 1)
	wsBase = strings.Replace(wsBase, "http://", "ws://", 1) + "/ws"

	var connected atomic.Int64
	var received atomic.Int64
	var latMu sync.Mutex
	latencies := make([]time.Duration, 0, *pushes)

	startConn := time.Now()
	var wg sync.WaitGroup
	sockets := make([]*websocket.Conn, *conns)

	for i := range *conns {
		userID := fmt.Sprintf("bench-u-%d", i)
		devID := fmt.Sprintf("bench-d-%d", i)
		tok, err := mintToken(ctx, client, *baseURL, *appKey, []byte(*appSecret), userID, devID)
		if err != nil {
			fmt.Fprintf(os.Stderr, "mint token %d failed: %v\n", i, err)
			continue
		}
		ws, _, err := websocket.Dial(ctx, wsBase, nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "ws dial %d failed: %v\n", i, err)
			continue
		}
		body, _ := protocol.MarshalPayload(protocol.CodecProto, protocol.AuthReq{
			AppID: appID, Token: tok, DeviceID: devID, Platform: "web",
		})
		raw, _ := protocol.EncodeFrame(protocol.Frame{
			Header: protocol.Header{Cmd: protocol.CmdAuthReq, Codec: protocol.CodecProto, SeqID: 1},
			Body:   body,
		})
		if err := ws.Write(ctx, websocket.MessageBinary, raw); err != nil {
			_ = ws.Close(websocket.StatusInternalError, "")
			continue
		}
		if _, _, err := ws.Read(ctx); err != nil {
			_ = ws.Close(websocket.StatusInternalError, "")
			continue
		}
		sockets[i] = ws
		connected.Add(1)

		wg.Go(func() {
			for {
				_, rawFrame, err := ws.Read(ctx)
				if err != nil {
					return
				}
				f, err := protocol.DecodeFrame(rawFrame)
				if err != nil || f.Header.Cmd != protocol.CmdPush {
					continue
				}
				var pm protocol.PushMessage
				if err := protocol.UnmarshalPayload(f.Header.Codec, f.Body, &pm); err == nil {
					d := time.Since(time.UnixMilli(pm.CreatedAtMS))
					latMu.Lock()
					latencies = append(latencies, d)
					latMu.Unlock()
					received.Add(1)

					ackBody, _ := protocol.MarshalPayload(f.Header.Codec, protocol.PushAck{
						MsgIDs: []int64{pm.MsgID}, MaxInboxSeq: pm.InboxSeq,
					})
					ackRaw, _ := protocol.EncodeFrame(protocol.Frame{
						Header: protocol.Header{Cmd: protocol.CmdPushAck, Codec: f.Header.Codec, SeqID: 2},
						Body:   ackBody,
					})
					_ = ws.Write(ctx, websocket.MessageBinary, ackRaw)
				}
			}
		})
	}
	fmt.Printf("Connected %d/%d WS clients in %v\n", connected.Load(), *conns, time.Since(startConn).Round(time.Millisecond))

	startPush := time.Now()
	for i := range *pushes {
		uid := fmt.Sprintf("bench-u-%d", i%*conns)
		_, _ = signedPost(ctx, client, *baseURL, "/v1/push", *appKey, []byte(*appSecret), map[string]any{
			"target_type": "user",
			"user_ids":    []string{uid},
			"payload":     map[string]any{"title": "Bench", "body": fmt.Sprintf("msg-%d", i)},
		})
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && int(received.Load()) < *pushes {
		time.Sleep(20 * time.Millisecond)
	}
	elapsed := time.Since(startPush)

	for _, ws := range sockets {
		if ws != nil {
			_ = ws.Close(websocket.StatusNormalClosure, "bench done")
		}
	}
	cancel()
	wg.Wait()

	slices.Sort(latencies)
	var p50, p95, p99 time.Duration
	if len(latencies) > 0 {
		p50 = latencies[len(latencies)*50/100]
		p95 = latencies[min(len(latencies)-1, len(latencies)*95/100)]
		p99 = latencies[min(len(latencies)-1, len(latencies)*99/100)]
	}
	fmt.Printf("Delivered %d/%d pushes in %v (%.1f msg/s) | p50=%v p95=%v p99=%v\n",
		received.Load(), *pushes, elapsed.Round(time.Millisecond),
		float64(received.Load())/elapsed.Seconds(),
		p50.Round(time.Millisecond), p95.Round(time.Millisecond), p99.Round(time.Millisecond))
}

func fetchFirstAppID(ctx context.Context, client *http.Client, adminURL, adminToken, appKey string) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, adminURL+"/v1/apps", nil)
	if err != nil {
		return 0, err
	}
	if adminToken != "" {
		req.Header.Set("Authorization", "Bearer "+adminToken)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return 0, fmt.Errorf("GET /v1/apps returned HTTP %d", resp.StatusCode)
	}
	var out struct {
		Apps []struct {
			AppID  string `json:"app_id"`
			AppKey string `json:"app_key"`
		} `json:"apps"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return 0, err
	}
	for _, a := range out.Apps {
		if a.AppKey == appKey {
			return strconv.ParseInt(a.AppID, 10, 64)
		}
	}
	return 0, fmt.Errorf("app_key %q not found", appKey)
}

func mintToken(ctx context.Context, client *http.Client, baseURL, appKey string, secret []byte, userID, deviceID string) (string, error) {
	raw, err := signedPost(ctx, client, baseURL, "/v1/auth/token", appKey, secret, map[string]any{
		"user_id": userID, "device_id": deviceID,
	})
	if err != nil {
		return "", err
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.Token == "" {
		return "", fmt.Errorf("unexpected token response: %s", string(raw))
	}
	return out.Token, nil
}

func signedPost(ctx context.Context, client *http.Client, baseURL, path, appKey string, secret []byte, body any) ([]byte, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	nonce := strconv.FormatInt(time.Now().UnixNano(), 10)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+path, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-App-Key", appKey)
	req.Header.Set("X-Timestamp", ts)
	req.Header.Set("X-Nonce", nonce)
	req.Header.Set("X-Signature", server.ComputeHMACSignature(secret, http.MethodPost, path, ts, nonce, raw))
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("http %d: %s", resp.StatusCode, buf.String())
	}
	return buf.Bytes(), nil
}
