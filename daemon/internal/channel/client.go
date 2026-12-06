package channel

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

// client calls the daemon's channel routes, signed with the pane's secret
// the way the hook shim signs agent events.
type client struct {
	env  Env
	http *http.Client
}

func newClient(env Env) *client {
	return &client{env: env, http: &http.Client{Timeout: 40 * time.Second}}
}

// post signs METHOD, path and body, as the daemon checks them.
func (c *client) post(ctx context.Context, route string, body []byte, into any) error {
	path := "/panes/" + c.env.PaneID + "/inbox/" + route
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.env.DaemonURL, "/")+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	var nonce [16]byte
	_, _ = rand.Read(nonce[:])
	mac := hmac.New(sha256.New, []byte(c.env.Secret))
	mac.Write([]byte(http.MethodPost + "\n" + path + "\n" + string(body)))
	req.Header.Set("X-Reck-Hook-Sig", hex.EncodeToString(mac.Sum(nil)))
	req.Header.Set("X-Reck-Hook-Ts", strconv.FormatInt(time.Now().Unix(), 10))
	req.Header.Set("X-Reck-Hook-Nonce", hex.EncodeToString(nonce[:]))
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	got, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("daemon answered %d: %s", resp.StatusCode, strings.TrimSpace(string(got)))
	}
	return json.Unmarshal(got, into)
}

func (c *client) wait(ctx context.Context) (proto.InboxWaitResponse, error) {
	var r proto.InboxWaitResponse
	return r, c.post(ctx, "wait", nil, &r)
}

func (c *client) read(ctx context.Context) (proto.InboxReadResponse, error) {
	var r proto.InboxReadResponse
	return r, c.post(ctx, "read", nil, &r)
}

func (c *client) request(ctx context.Context, text string) (proto.InboxRequestResponse, error) {
	var r proto.InboxRequestResponse
	body, _ := json.Marshal(proto.InboxRequestRequest{Text: text})
	return r, c.post(ctx, "request", body, &r)
}
