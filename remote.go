package main

// Remote commands managed from the phone: screenshots, shell, location,
// groups, schedules, auto-start, file push, PIN-gated destructive actions,
// rate limiting and the audit log.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// --- rate limit + audit -------------------------------------------------

func (b *Bot) limited(chatID int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	cut := now.Add(-time.Minute)
	kept := b.limiter[chatID][:0]
	for _, t := range b.limiter[chatID] {
		if t.After(cut) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= 20 {
		b.limiter[chatID] = kept
		return false
	}
	b.limiter[chatID] = append(kept, now)
	return true
}

func (b *Bot) audit(chatID int64, text string) {
	path := filepath.Join(filepath.Dir(configPath()), "audit.log")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s\t%d\t%s\n", time.Now().Format("2006-01-02 15:04:05"), chatID, text)
}

// checkPin gates destructive commands when a PIN is configured.
func (b *Bot) checkPin(chatID int64, arg string) bool {
	pin := strings.TrimSpace(b.cfg.Pin)
	if pin == "" {
		return true
	}
	if strings.TrimSpace(arg) == pin {
		return true
	}
	b.send(chatID, "PIN required for this command")
	return false
}

// --- scheduler -----------------------------------------------------------

type schedItem struct {
	At     string
	Cmd    string
	ChatID int64
	Last   time.Time
}

type scheduler struct {
	mu    sync.Mutex
	items map[string]*schedItem
}

// RunScheduler executes scheduled commands once per day at their HH:MM.
func (b *Bot) RunScheduler(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			hm := now.Format("15:04")
			var due []*schedItem
			b.sched.mu.Lock()
			for _, it := range b.sched.items {
				if it.At == hm && (it.Last.IsZero() || now.Sub(it.Last) > 20*time.Hour) {
					it.Last = now
					due = append(due, it)
				}
			}
			b.sched.mu.Unlock()
			for _, it := range due {
				b.send(it.ChatID, "scheduled: "+it.Cmd)
				b.handle(it.ChatID, it.Cmd)
			}
		}
	}
}

// RunHeartbeat pings the authorized chats every 30 minutes, so silence on the
// phone means the laptop went away.
func (b *Bot) RunHeartbeat(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			b.broadcast("heartbeat: laptop alive - " + systemStats())
		}
	}
}

// --- commands ------------------------------------------------------------

// handleRemote runs phase-2 commands; it reports whether the command was one.
func (b *Bot) handleRemote(chatID int64, cmd, arg string) bool {
	switch cmd {
	case "/screen":
		path := filepath.Join(os.TempDir(), fmt.Sprintf("screen_%d.png", time.Now().Unix()))
		if err := screenshot(path); err != nil {
			b.send(chatID, "screen failed: "+err.Error())
			return true
		}
		defer os.Remove(path)
		if err := b.sendDocument(chatID, path); err != nil {
			b.send(chatID, "screen send failed: "+err.Error())
		}
		return true
	case "/run":
		if arg == "" {
			b.send(chatID, "usage: /run <command>")
			return true
		}
		out, err := runShell(arg)
		state := "ok"
		if err != nil {
			state = "exit error"
		}
		text := strings.TrimSpace(out)
		if text == "" {
			text = "(no output)"
		}
		b.send(chatID, "> "+arg+"\n"+state+"\n"+text)
		return true
	case "/locate", "/location":
		b.send(chatID, "resolving location...")
		lat, lon, acc, err := wifiLocation()
		if err != nil {
			ilat, ilon, label, ierr := ipLocation()
			if ierr != nil {
				b.send(chatID, "location failed: "+err.Error()+" / ip fallback: "+ierr.Error())
				return true
			}
			b.send(chatID, fmt.Sprintf("approximate location (IP): %s\n%.4f, %.4f\n%s\n(precise Wi-Fi location needs Location services: ms-settings:privacy-location)", label, ilat, ilon, mapsLink(ilat, ilon)))
			return true
		}
		b.send(chatID, fmt.Sprintf("location: %.5f, %.5f (±%.0fm)\n%s", lat, lon, acc, mapsLink(lat, lon)))
		return true
	case "/uptime":
		b.send(chatID, "bot "+uptimeLine(b.started)+"\n"+systemStats())
		return true
	case "/autostart":
		enable := strings.EqualFold(strings.TrimSpace(arg), "on")
		if err := setAutoStart(enable); err != nil {
			b.send(chatID, "autostart failed: "+err.Error())
			return true
		}
		b.cfg.AutoStart = enable
		_ = b.cfg.save()
		b.send(chatID, "auto-start at login: "+strconv.FormatBool(enable))
		return true
	case "/groups":
		if len(b.cfg.Groups) == 0 {
			b.send(chatID, "(no groups) - add with /group <name> <full path>")
			return true
		}
		var sb strings.Builder
		for name, paths := range b.cfg.Groups {
			sb.WriteString(fmt.Sprintf("%s (%d): %s\n", name, len(paths), strings.Join(paths, ", ")))
		}
		b.send(chatID, sb.String())
		return true
	case "/group":
		parts := strings.SplitN(arg, " ", 2)
		if len(parts) != 2 || strings.TrimSpace(parts[1]) == "" {
			b.send(chatID, "usage: /group <name> <full path>")
			return true
		}
		name := parts[0]
		path := strings.TrimSpace(parts[1])
		if b.cfg.Groups == nil {
			b.cfg.Groups = map[string][]string{}
		}
		b.cfg.Groups[name] = append(b.cfg.Groups[name], path)
		_ = b.cfg.save()
		b.send(chatID, fmt.Sprintf("group %s += %s", name, path))
		return true
	case "/startgroup":
		paths := b.cfg.Groups[arg]
		if len(paths) == 0 {
			b.send(chatID, "unknown group: "+arg)
			return true
		}
		ok := 0
		for _, p := range paths {
			if startApp(p) == nil {
				ok++
			}
		}
		b.send(chatID, fmt.Sprintf("group %s: started %d/%d", arg, ok, len(paths)))
		return true
	case "/stopgroup":
		paths := b.cfg.Groups[arg]
		if len(paths) == 0 {
			b.send(chatID, "unknown group: "+arg)
			return true
		}
		killed := 0
		for _, p := range paths {
			killed += killByName(filepath.Base(p))
		}
		b.send(chatID, fmt.Sprintf("group %s: stopped %d process(es)", arg, killed))
		return true
	case "/at":
		parts := strings.SplitN(arg, " ", 2)
		if len(parts) != 2 || !strings.Contains(parts[0], ":") {
			b.send(chatID, "usage: /at HH:MM <command...>")
			return true
		}
		key := fmt.Sprintf("%d|%s|%s", chatID, parts[0], parts[1])
		b.sched.mu.Lock()
		b.sched.items[key] = &schedItem{At: parts[0], Cmd: parts[1], ChatID: chatID}
		b.sched.mu.Unlock()
		b.send(chatID, "scheduled daily at "+parts[0]+": "+parts[1])
		return true
	case "/sched":
		b.sched.mu.Lock()
		var sb strings.Builder
		for _, it := range b.sched.items {
			sb.WriteString(fmt.Sprintf("%s  %s\n", it.At, it.Cmd))
		}
		b.sched.mu.Unlock()
		if sb.Len() == 0 {
			b.send(chatID, "(nothing scheduled)")
		} else {
			b.send(chatID, sb.String())
		}
		return true
	case "/killall":
		if !b.checkPin(chatID, arg) {
			return true
		}
		killed := 0
		for _, w := range b.cfg.Watch {
			killed += killByName(w.Name)
		}
		b.send(chatID, fmt.Sprintf("killed %d watched process(es)", killed))
		return true
	case "/photo", "/camera":
		path := filepath.Join(os.TempDir(), fmt.Sprintf("photo_%d.png", time.Now().Unix()))
		if err := photoCapture(path); err != nil {
			b.send(chatID, "photo failed: "+err.Error())
			return true
		}
		defer os.Remove(path)
		if err := b.sendDocument(chatID, path); err != nil {
			b.send(chatID, "photo send failed: "+err.Error())
		}
		return true
	case "/listen", "/mic":
		secs := 5
		if n, err := strconv.Atoi(strings.TrimSpace(arg)); err == nil && n > 0 {
			secs = n
		}
		path := filepath.Join(os.TempDir(), fmt.Sprintf("mic_%d.wav", time.Now().Unix()))
		b.send(chatID, fmt.Sprintf("recording %ds from the microphone...", secs))
		if err := recordWav(secs, path); err != nil {
			b.send(chatID, "listen failed: "+err.Error())
			return true
		}
		defer os.Remove(path)
		if err := b.sendDocument(chatID, path); err != nil {
			b.send(chatID, "audio send failed: "+err.Error())
		}
		return true
	}
	return false
}

// handleDocument saves files pushed from the phone into the inbox folder.
func (b *Bot) handleDocument(chatID int64, fileID, name string, size int64) {
	if !b.cfg.allowed(chatID) {
		b.send(chatID, "Unauthorized.")
		return
	}
	if size > 49*1024*1024 {
		b.send(chatID, "file too large (Telegram bot limit is 49 MB)")
		return
	}
	b.audit(chatID, "document:"+name)
	path, err := downloadTelegramFile(b.token, fileID, b.cfg.inboxDir())
	if err != nil {
		b.send(chatID, "put failed: "+err.Error())
		return
	}
	b.send(chatID, "saved: "+path)
}
