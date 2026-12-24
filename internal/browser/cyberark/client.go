package cyberark

import "edgeai/internal/browser"

type Client struct{ *browser.Browser }

func New(b *browser.Browser) *Client { return &Client{b} }
