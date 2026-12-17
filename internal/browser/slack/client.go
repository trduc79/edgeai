package slack

import "edgeai/internal/browser"

// Client drives Slack on the web (app.slack.com) through a browser connection. Read-only.
type Client struct{ *browser.Browser }

// New returns a Slack client that uses b.
func New(b *browser.Browser) *Client { return &Client{b} }
