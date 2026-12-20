package tally

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf16"
)

const maxAnswer = 512 << 20

// Client sends read-only requests to Tally. Tally can be slow and fragile, so every request is retried gently and followed by a pause.
type Client struct {
	HTTP  *http.Client
	Pause time.Duration
	Log   func(format string, args ...any)
	Sleep func(ctx context.Context, d time.Duration)
}

// NewClient makes a Client with a long timeout, because Tally can take minutes over a large month.
func NewClient(pause time.Duration, logf func(string, ...any)) *Client {
	return &Client{HTTP: &http.Client{Timeout: 15 * time.Minute}, Pause: pause, Log: logf, Sleep: sleep}
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// Do posts body to Tally at address (host:port) and returns the answer as UTF-8 text.
func (c *Client) Do(ctx context.Context, address, body, label string) (string, error) {
	var last error
	for attempt := 1; attempt <= 3; attempt++ {
		text, err := c.once(ctx, address, body)
		if err == nil {
			c.Sleep(ctx, c.Pause)
			return text, nil
		}
		last = err
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		c.Log("Tally request failed (%s, attempt %d): %v", label, attempt, err)
		c.Sleep(ctx, time.Duration(attempt)*5*time.Second)
	}
	return "", fmt.Errorf("could not read %s from Tally at %s: %w", label, address, last)
}

func (c *Client) once(ctx context.Context, address, body string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+address, strings.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "text/xml")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("Tally answered %d", res.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	if err != nil {
		return "", err
	}
	text := DecodeText(raw)
	if !strings.Contains(text, "<ENVELOPE") {
		return "", errors.New("Tally sent something that is not XML")
	}
	return text, nil
}

// DecodeText turns Tally's answer into UTF-8: Tally may answer in UTF-16 (with or without a byte order mark).
func DecodeText(raw []byte) string {
	switch {
	case bytes.HasPrefix(raw, []byte{0xFF, 0xFE}):
		return utf16Text(raw[2:], false)
	case bytes.HasPrefix(raw, []byte{0xFE, 0xFF}):
		return utf16Text(raw[2:], true)
	case bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}):
		return string(raw[3:])
	case len(raw) >= 4 && raw[1] == 0 && raw[3] == 0:
		return utf16Text(raw, false)
	}
	return string(raw)
}

func utf16Text(raw []byte, bigEndian bool) string {
	units := make([]uint16, 0, len(raw)/2)
	for i := 0; i+1 < len(raw); i += 2 {
		if bigEndian {
			units = append(units, uint16(raw[i])<<8|uint16(raw[i+1]))
		} else {
			units = append(units, uint16(raw[i+1])<<8|uint16(raw[i]))
		}
	}
	return string(utf16.Decode(units))
}
