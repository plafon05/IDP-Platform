// Package lms implements the HTTPS LMS pull contract.
package lms

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Config struct {
	Source     string
	CoursesURL string
	ResultsURL string
	Token      string
	Interval   time.Duration
}

type Client struct {
	Config
	http *http.Client
}

type Course struct {
	ID       string `json:"course_id"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	Revision int64  `json:"revision"`
	Active   *bool  `json:"active"`
}

type Result struct {
	ID         string    `json:"result_id"`
	CourseID   string    `json:"course_id"`
	Employee   string    `json:"employee_id"`
	Revision   int64     `json:"revision"`
	Completed  *bool     `json:"completed"`
	At         time.Time `json:"result_at"`
	Score      *int      `json:"score"`
	Assignment *string   `json:"assignment_id"`
}

type Page[T any] struct {
	Items []T     `json:"items"`
	Next  *string `json:"next_cursor"`
}

func HTTPS(value string) bool {
	parsed, err := url.Parse(value)
	return err == nil && parsed.Scheme == "https" && parsed.Hostname() != "" && parsed.User == nil && parsed.Fragment == ""
}

func Identifier(value string) bool {
	return value != "" && len(value) <= 200 && strings.TrimSpace(value) == value && !strings.ContainsRune(value, 0)
}

func New(config Config, transport http.RoundTripper, timeout time.Duration) (*Client, error) {
	if !Identifier(config.Source) || !HTTPS(config.CoursesURL) || !HTTPS(config.ResultsURL) || config.Token == "" ||
		strings.ContainsAny(config.Token, "\r\n") || timeout <= 0 || config.Interval <= 0 {
		return nil, errors.New("invalid LMS configuration")
	}
	return &Client{Config: config, http: &http.Client{
		Timeout: timeout, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func Fetch[T Course | Result](ctx context.Context, c *Client, endpoint, cursor string) (Page[T], error) {
	var page Page[T]
	target, err := url.Parse(endpoint)
	if err != nil {
		return page, err
	}
	query := target.Query()
	query.Set("cursor", cursor)
	target.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return page, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return page, errors.New("LMS transport failure")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return page, fmt.Errorf("LMS HTTP %d", resp.StatusCode)
	}
	const limit = 2 << 20
	payload, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(payload) > limit || json.Unmarshal(payload, &page) != nil || page.Items == nil || len(page.Items) > 500 ||
		page.Next == nil || len(*page.Next) > 2000 || strings.ContainsRune(*page.Next, 0) || (*page.Next == cursor || *page.Next == "") && len(page.Items) > 0 || *page.Next == "" && cursor != "" {
		return page, errors.New("invalid LMS page")
	}
	return page, nil
}
