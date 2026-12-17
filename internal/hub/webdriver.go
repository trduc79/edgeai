package hub

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"edgeai/internal/browser"
	"edgeai/internal/webdriver"
)

// startWebDriver serves the Selenium / W3C WebDriver endpoint when EDGEAI_WEBDRIVER is set (to a port, or to
// 1 for Selenium's usual 4444). It is off by default: it lets any local program drive the signed-in browser,
// so it listens on 127.0.0.1 only, refuses requests from web pages, and EDGEAI_WEBDRIVER_TOKEN, when set, is
// required as the password of HTTP basic auth.
//
// Like the portal it keeps its port across a master handover: it waits for the old master to let go of it
// rather than moving to another one.
func (m *master) startWebDriver() {
	env := strings.TrimSpace(os.Getenv("EDGEAI_WEBDRIVER"))
	if env == "" || env == "0" || strings.EqualFold(env, "off") || strings.EqualFold(env, "false") {
		return
	}
	port := 4444
	if n, err := strconv.Atoi(env); err == nil && n > 1 {
		port = n
	}
	srv := webdriver.New(func(profile string) (*browser.Browser, error) {
		lp, err := m.pick(RunRequest{Profile: profile})
		if err != nil {
			return nil, err
		}
		return lp.local.B, nil
	}, os.Getenv("EDGEAI_WEBDRIVER_TOKEN"))
	m.wd = srv
	m.wdStop = make(chan struct{})
	m.wdHTTP = &http.Server{Handler: srv, ReadHeaderTimeout: 10 * time.Second}
	stop, hs := m.wdStop, m.wdHTTP
	go func() {
		warned := false
		for {
			ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
			if err == nil {
				logf("webdriver: Selenium endpoint on http://127.0.0.1:%d (also /wd/hub)", port)
				_ = hs.Serve(ln)
				return
			}
			if !warned {
				warned = true
				logf("webdriver: port %d is in use; waiting for it (%v)", port, err)
			}
			select {
			case <-stop:
				return
			case <-time.After(500 * time.Millisecond):
			}
		}
	}()
}

func (m *master) closeWebDriver() {
	if m.wdStop != nil {
		select {
		case <-m.wdStop:
		default:
			close(m.wdStop)
		}
	}
	if m.wd != nil {
		m.wd.Close()
	}
	if m.wdHTTP != nil {
		_ = m.wdHTTP.Close()
	}
}
