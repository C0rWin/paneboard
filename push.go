package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// telegramAPI is a variable so tests can point it at a local server.
var telegramAPI = "https://api.telegram.org"

// push sends an event to the phone through whichever of ntfy and Telegram is configured.
// It never blocks the daemon: each request runs in its own goroutine with a timeout.
func push(title, body string) {
	if u := cfg.Push.Ntfy; u != "" {
		go send(func(ctx context.Context) (*http.Request, error) {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, strings.NewReader(body))
			if err == nil {
				req.Header.Set("Title", title)
				req.Header.Set("Tags", "robot")
			}
			return req, err
		})
	}
	if tok, chat := cfg.Push.TelegramToken, cfg.Push.TelegramChat; tok != "" && chat != "" {
		form := url.Values{"chat_id": {chat}, "text": {title + "\n" + body}, "disable_web_page_preview": {"true"}}
		go send(func(ctx context.Context) (*http.Request, error) {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, telegramAPI+"/bot"+tok+"/sendMessage", strings.NewReader(form.Encode()))
			if err == nil {
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			}
			return req, err
		})
	}
}

func send(build func(ctx context.Context) (*http.Request, error)) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := build(ctx)
	if err != nil {
		log.Printf("push: %v", err)
		return
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		// url.Error repeats the URL, and the Telegram one carries the bot token.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		log.Printf("push %s: %v", req.URL.Host, err)
		return
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 300 {
		log.Printf("push %s: %s", req.URL.Host, resp.Status)
	}
}
