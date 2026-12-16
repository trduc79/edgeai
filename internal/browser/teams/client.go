package teams

import "edgeai/internal/browser"

// Client drives Microsoft Teams web through a browser connection.
type Client struct{ *browser.Browser }

// New returns an Outlook client that uses b.
func New(b *browser.Browser) *Client { return &Client{b} }
