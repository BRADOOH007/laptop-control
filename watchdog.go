package main

// Watchdog: keeps watched bots alive. Every 20s it checks each watched name
// and restarts it from its path when it died, alerting through the bot.

import (
	"context"
	"sync"
	"time"
)

type Watchdog struct {
	cfg    *Config
	mu     sync.Mutex
	alert  func(string)
	Events chan string
}

func NewWatchdog(cfg *Config) *Watchdog {
	return &Watchdog{cfg: cfg, Events: make(chan string, 100)}
}

func (w *Watchdog) SetAlert(fn func(string)) {
	w.mu.Lock()
	w.alert = fn
	w.mu.Unlock()
}

func (w *Watchdog) notify(text string) {
	select {
	case w.Events <- text:
	default:
	}
	w.mu.Lock()
	fn := w.alert
	w.mu.Unlock()
	if fn != nil {
		fn(text)
	}
}

func (w *Watchdog) Run(ctx context.Context) {
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.checkOnce()
		}
	}
}

func (w *Watchdog) checkOnce() {
	for _, item := range w.cfg.Watch {
		name := item.Name
		if name == "" {
			continue
		}
		if processRunning(name) {
			continue
		}
		if item.Path == "" {
			w.notify("watchdog: " + name + " is down (no path to restart it)")
			continue
		}
		if err := startApp(item.Path); err != nil {
			w.notify("watchdog: " + name + " is down and restart failed: " + err.Error())
			continue
		}
		w.notify("watchdog: " + name + " was down - restarted " + item.Path)
	}
}
