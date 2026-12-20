// Package erp is the agent's side of the ERP's /api/tally-agent endpoints.
package erp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/mirzasaikatahmmed/tally-agent/internal/tally"
)

// ErrUnauthorized means the ERP does not accept the agent token. Retrying will not help.
var ErrUnauthorized = errors.New("the ERP does not accept this agent token: make a new one on the Branches screen")

// Job is a Sync that someone asked for.
type Job struct {
	ID       string  `json:"id"`
	Host     string  `json:"host"`
	Port     int     `json:"port"`
	Full     bool    `json:"full"`
	ReadFrom *string `json:"readFrom"`
}

// Chunk is what the ERP answers after it received a slice of vouchers.
type Chunk struct {
	Vouchers int `json:"vouchers"`
	Added    int `json:"added"`
	Skipped  int `json:"skipped"`
}

// Client calls the ERP with the branch's agent token.
type Client struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
}

// NewClient makes a Client. A slice of vouchers can be large, so the timeout is generous.
func NewClient(baseURL, token string) *Client {
	return &Client{BaseURL: baseURL, Token: token, HTTP: &http.Client{Timeout: 10 * time.Minute}}
}

// NextJob asks whether a Sync was requested for this branch. It returns nil when there is nothing to do.
func (c *Client) NextJob(ctx context.Context) (*Job, error) {
	var out struct {
		Job *Job `json:"job"`
	}
	if err := c.call(ctx, http.MethodGet, "job", nil, &out); err != nil {
		return nil, err
	}
	return out.Job, nil
}

// SendVouchers hands one slice of Tally's vouchers to the ERP, which adds the ones it does not have.
func (c *Client) SendVouchers(ctx context.Context, runID, xml string, masters tally.Masters) (Chunk, error) {
	var out Chunk
	body := map[string]any{"xml": xml, "masters": masters}
	err := c.call(ctx, http.MethodPost, "runs/"+runID+"/vouchers", body, &out)
	return out, err
}

// Finish tells the ERP how the Sync ended.
func (c *Client) Finish(ctx context.Context, runID string, ok bool, message string) error {
	if len(message) > 900 {
		message = message[:900]
	}
	return c.call(ctx, http.MethodPost, "runs/"+runID+"/finish", map[string]any{"ok": ok, "message": message}, nil)
}

func (c *Client) call(ctx context.Context, method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+"/api/tally-agent/"+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized {
		return ErrUnauthorized
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		text, _ := io.ReadAll(io.LimitReader(res.Body, 300))
		return fmt.Errorf("the ERP answered %d: %s", res.StatusCode, text)
	}
	if out == nil || res.StatusCode == http.StatusNoContent {
		return nil
	}
	return json.NewDecoder(res.Body).Decode(out)
}
