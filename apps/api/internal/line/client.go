package line

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"
)

// Credentials identify a Messaging API channel.
type Credentials struct {
	ChannelID     string
	ChannelSecret string
}

// Client talks to the LINE Platform. Base URLs are configurable so the worker can run
// against a local mock.
type Client struct {
	http     *http.Client
	apiBase  string
	dataBase string
	rdb      *redis.Client
	tokenTTL time.Duration
	maxBytes int64
	issue    singleflight.Group
}

func NewClient(httpClient *http.Client, apiBase, dataBase string, rdb *redis.Client, tokenTTL time.Duration, maxContentBytes int64) *Client {
	return &Client{http: httpClient, apiBase: apiBase, dataBase: dataBase, rdb: rdb, tokenTTL: tokenTTL, maxBytes: maxContentBytes}
}

// APIError is a non-2xx response from LINE.
type APIError struct {
	Status int
	Body   string
}

func (e *APIError) Error() string { return fmt.Sprintf("line api: status %d: %s", e.Status, e.Body) }

// Retryable reports whether the request may succeed later (rate limit or server error).
func (e *APIError) Retryable() bool { return e.Status == http.StatusTooManyRequests || e.Status >= 500 }

// AccessToken returns a stateless channel access token (valid 15 minutes), cached in Redis
// for tokenTTL (default 12 minutes) so it is always refreshed before it expires.
func (c *Client) AccessToken(ctx context.Context, cred Credentials) (string, error) {
	key := "line:token:" + cred.ChannelID
	if tok, err := c.rdb.Get(ctx, key).Result(); err == nil && tok != "" {
		return tok, nil
	} else if err != nil && !errors.Is(err, redis.Nil) {
		return "", fmt.Errorf("line token cache: %w", err)
	}
	// Concurrent jobs for the same channel share one token request.
	v, err, _ := c.issue.Do(cred.ChannelID, func() (any, error) { return c.issueToken(ctx, cred, key) })
	if err != nil {
		return "", err
	}
	return v.(string), nil
}

func (c *Client) issueToken(ctx context.Context, cred Credentials, key string) (string, error) {
	form := url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {cred.ChannelID},
		"client_secret": {cred.ChannelSecret},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.apiBase+"/oauth2/v3/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := c.doJSON(req, &out); err != nil {
		return "", err
	}
	if out.AccessToken == "" {
		return "", errors.New("line token: empty access_token")
	}
	ttl := c.tokenTTL
	if lifetime := time.Duration(out.ExpiresIn) * time.Second; lifetime > 0 && ttl > lifetime-time.Minute {
		ttl = lifetime - time.Minute
	}
	if ttl > 0 {
		_ = c.rdb.Set(ctx, key, out.AccessToken, ttl).Err()
	}
	return out.AccessToken, nil
}

// Content downloads image bytes for a message (GET api-data.line.me/v2/bot/message/{id}/content).
// LINE does not keep content forever, so callers persist it to object storage right away.
func (c *Client) Content(ctx context.Context, token, messageID string) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.dataBase+"/v2/bot/message/"+url.PathEscape(messageID)+"/content", nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return nil, "", &APIError{Status: resp.StatusCode, Body: string(b)}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, c.maxBytes+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(data)) > c.maxBytes {
		return nil, "", fmt.Errorf("line content: larger than %d bytes", c.maxBytes)
	}
	return data, resp.Header.Get("Content-Type"), nil
}

// TextMessage is the only outgoing message type MVP v1 sends.
type TextMessage struct {
	Type       string `json:"type"`
	Text       string `json:"text"`
	QuoteToken string `json:"quoteToken,omitempty"`
}

func Text(text, quoteToken string) TextMessage {
	return TextMessage{Type: "text", Text: text, QuoteToken: quoteToken}
}

// Reply sends a reply. A reply token is single-use and valid for about one minute; callers
// must check its age first and must never retry a reply after a timeout.
// It returns the ids of the messages LINE sent.
func (c *Client) Reply(ctx context.Context, token, replyToken string, msgs ...TextMessage) ([]string, error) {
	body, err := json.Marshal(map[string]any{"replyToken": replyToken, "messages": msgs})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.apiBase+"/v2/bot/message/reply", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	var out struct {
		SentMessages []struct {
			ID string `json:"id"`
		} `json:"sentMessages"`
	}
	if err := c.doJSON(req, &out); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(out.SentMessages))
	for _, m := range out.SentMessages {
		ids = append(ids, m.ID)
	}
	return ids, nil
}

func (c *Client) doJSON(req *http.Request, out any) error {
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return &APIError{Status: resp.StatusCode, Body: truncate(string(b), 512)}
	}
	if out != nil && len(b) > 0 {
		return json.Unmarshal(b, out)
	}
	return nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
