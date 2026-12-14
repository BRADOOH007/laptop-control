package main

// Telegram bot: long polling (no webhook, no open port needed). Only chats in
// the allow-list can command the laptop; anyone else is told their chat id.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Bot struct {
	token string
	cfg   *Config
	wd    *Watchdog

	started time.Time
	mu      sync.Mutex
	limiter map[int64][]time.Time
	sched   *scheduler
}

func NewBot(cfg *Config, wd *Watchdog) *Bot {
	b := &Bot{token: strings.TrimSpace(cfg.TelegramToken), cfg: cfg, wd: wd, started: time.Now(), limiter: map[int64][]time.Time{}}
	b.sched = &scheduler{items: map[string]*schedItem{}}
	return b
}

func (b *Bot) ready() bool { return b.token != "" }

func (b *Bot) api(ctx context.Context, method string, payload any) ([]byte, error) {
	url := "https://api.telegram.org/bot" + b.token + "/" + method
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, "POST", url, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(resp.Body)
}

func (b *Bot) send(chatID int64, text string) {
	if len(text) > 4000 {
		text = text[:4000] + "…"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, _ = b.api(ctx, "sendMessage", map[string]any{"chat_id": chatID, "text": text})
}

func (b *Bot) broadcast(text string) {
	for _, id := range b.cfg.AllowedChats {
		go b.send(id, text)
	}
}

// sendDocument uploads one file (multipart) - Telegram's bot limit is 50 MB.
func (b *Bot) sendDocument(chatID int64, path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("is a directory")
	}
	if info.Size() > 49*1024*1024 {
		return fmt.Errorf("file too large for Telegram (%d MB, limit 49)", info.Size()/1024/1024)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("chat_id", strconv.FormatInt(chatID, 10))
	part, err := mw.CreateFormFile("document", filepath.Base(path))
	if err != nil {
		return err
	}
	if _, err := io.Copy(part, f); err != nil {
		return err
	}
	mw.Close()
	url := "https://api.telegram.org/bot" + b.token + "/sendDocument"
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", url, &buf)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		raw, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("telegram %d: %s", resp.StatusCode, string(raw)[:200])
	}
	return nil
}

// Run long-polls updates until the context is cancelled.
func (b *Bot) Run(ctx context.Context) {
	if !b.ready() {
		return
	}
	offset := int64(0)
	go b.RunHeartbeat(ctx)
	go b.RunScheduler(ctx)
	for ctx.Err() == nil {
		pollCtx, cancel := context.WithTimeout(ctx, 40*time.Second)
		raw, err := b.api(pollCtx, "getUpdates", map[string]any{"offset": offset, "timeout": 25})
		cancel()
		if err != nil {
			time.Sleep(3 * time.Second)
			continue
		}
		var resp struct {
			Ok     bool `json:"ok"`
			Result []struct {
				UpdateID int64 `json:"update_id"`
				Message  *struct {
					Chat struct {
						ID int64 `json:"id"`
					} `json:"chat"`
					Text     string `json:"text"`
					Document *struct {
						FileID   string `json:"file_id"`
						FileName string `json:"file_name"`
						FileSize int64  `json:"file_size"`
					} `json:"document"`
				} `json:"message"`
			} `json:"result"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			time.Sleep(2 * time.Second)
			continue
		}
		for _, u := range resp.Result {
			offset = u.UpdateID + 1
			if u.Message == nil {
				continue
			}
			if u.Message.Document != nil {
				b.handleDocument(u.Message.Chat.ID, u.Message.Document.FileID, u.Message.Document.FileName, u.Message.Document.FileSize)
				continue
			}
			if strings.TrimSpace(u.Message.Text) != "" {
				b.handle(u.Message.Chat.ID, u.Message.Text)
			}
		}
	}
}

func (b *Bot) handle(chatID int64, text string) {
	text = strings.TrimSpace(text)
	fields := strings.Fields(text)
	cmd := strings.ToLower(fields[0])
	arg := strings.TrimSpace(strings.TrimPrefix(text, fields[0]))
	if !b.cfg.allowed(chatID) {
		b.send(chatID, fmt.Sprintf(
			"Unauthorized.\nYour chat id is %d.\nAdd it to allowed_chat_ids in %s, or use the TUI to authorize it.",
			chatID, configPath(),
		))
		return
	}
	if !b.limited(chatID) {
		b.send(chatID, "rate limited - try again in a moment")
		return
	}
	b.audit(chatID, text)
	if b.handleRemote(chatID, cmd, arg) {
		return
	}
	switch cmd {
	case "/help", "/start":
		b.send(chatID, strings.Join([]string{
			"Laptop control:",
			"/status - uptime, memory, watched bots",
			"/ps [filter] - top processes",
			"/kill <pid|name> - stop a process",
			"/startapp <full path> - launch a program",
			"/screen - screenshot of the laptop",
			"/photo - camera snapshot",
			"/listen [seconds] - record the microphone",
			"/run <command> - run a shell command",
			"/locate - where the laptop is (Wi-Fi based)",
			"/clean - delete temp files",
			"/bin - empty the recycle bin",
			"/lock [pin] - lock the screen",
			"/get <path> - send me a file from the laptop",
			"send a file here to save it on the laptop",
			"/watch <name>=<path> - keep a bot running",
			"/unwatch <name> - stop watching",
			"/watchlist - what is watched",
			"/group <name> <path> - add to a named group",
			"/groups - list groups",
			"/startgroup <name> - start every exe in a group",
			"/stopgroup <name> - stop them",
			"/at HH:MM <command> - run daily at a time",
			"/sched - list scheduled commands",
			"/autostart on|off - start the bot at login",
			"/killall [pin] - stop all watched bots",
		}, "\n"))
	case "/status":
		lines := []string{systemStats(), "watched bots:"}
		if len(b.cfg.Watch) == 0 {
			lines = append(lines, "  (none)")
		}
		for _, w := range b.cfg.Watch {
			state := "down"
			if processRunning(w.Name) {
				state = "running"
			}
			lines = append(lines, fmt.Sprintf("  %s: %s", w.Name, state))
		}
		b.send(chatID, strings.Join(lines, "\n"))
	case "/ps":
		procs, err := listProcesses()
		if err != nil {
			b.send(chatID, "error: "+err.Error())
			return
		}
		filter := strings.ToLower(arg)
		var sb strings.Builder
		n := 0
		for _, p := range procs {
			if filter != "" && !strings.Contains(strings.ToLower(p.Name), filter) {
				continue
			}
			sb.WriteString(fmt.Sprintf("%-24s pid %-7d mem %5.0f MB\n", p.Name, p.PID, float64(p.Memory)/1024/1024))
			n++
			if n >= 20 {
				break
			}
		}
		if n == 0 {
			b.send(chatID, "no processes matched")
			return
		}
		b.send(chatID, sb.String())
	case "/kill":
		if arg == "" {
			b.send(chatID, "usage: /kill <pid|name>")
			return
		}
		if pid, err := strconv.Atoi(arg); err == nil {
			if err := killProcess(uint32(pid)); err != nil {
				b.send(chatID, "kill failed: "+err.Error())
				return
			}
			b.send(chatID, fmt.Sprintf("killed pid %d", pid))
			return
		}
		name := arg
		if !strings.HasSuffix(strings.ToLower(name), ".exe") {
			name += ".exe"
		}
		n := killByName(name)
		if n == 0 {
			b.send(chatID, "nothing killed for "+name)
			return
		}
		b.send(chatID, fmt.Sprintf("killed %d process(es): %s", n, name))
	case "/startapp":
		if err := startApp(arg); err != nil {
			b.send(chatID, "start failed: "+err.Error())
			return
		}
		b.send(chatID, "started: "+arg)
	case "/clean":
		freed, removed, skipped, _ := cleanTemp()
		b.send(chatID, fmt.Sprintf("temp cleaned: %d file(s), %.0f MB freed, %d skipped (in use)", removed, freed, skipped))
	case "/bin":
		if err := emptyRecycleBin(); err != nil {
			b.send(chatID, "recycle bin: "+err.Error())
			return
		}
		b.send(chatID, "recycle bin emptied")
	case "/lock":
		if !b.checkPin(chatID, arg) {
			return
		}
		if err := lockWorkstation(); err != nil {
			b.send(chatID, "lock failed: "+err.Error())
			return
		}
		b.send(chatID, "locked")
	case "/get":
		if arg == "" {
			b.send(chatID, "usage: /get <path>")
			return
		}
		if err := b.sendDocument(chatID, arg); err != nil {
			b.send(chatID, "get failed: "+err.Error())
			return
		}
	case "/watch":
		parts := strings.SplitN(arg, "=", 2)
		if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
			b.send(chatID, "usage: /watch <name>=<full path>")
			return
		}
		name := strings.TrimSpace(parts[0])
		path := strings.TrimSpace(parts[1])
		replaced := false
		for i := range b.cfg.Watch {
			if strings.EqualFold(b.cfg.Watch[i].Name, name) {
				b.cfg.Watch[i].Path = path
				replaced = true
			}
		}
		if !replaced {
			b.cfg.Watch = append(b.cfg.Watch, WatchItem{Name: name, Path: path})
		}
		_ = b.cfg.save()
		b.send(chatID, fmt.Sprintf("watching %s -> %s (restarts if it dies)", name, path))
	case "/unwatch":
		kept := b.cfg.Watch[:0]
		for _, w := range b.cfg.Watch {
			if !strings.EqualFold(w.Name, arg) {
				kept = append(kept, w)
			}
		}
		b.cfg.Watch = kept
		_ = b.cfg.save()
		b.send(chatID, "unwatched: "+arg)
	case "/watchlist":
		if len(b.cfg.Watch) == 0 {
			b.send(chatID, "(nothing watched)")
			return
		}
		var sb strings.Builder
		for _, w := range b.cfg.Watch {
			state := "down"
			if processRunning(w.Name) {
				state = "running"
			}
			sb.WriteString(fmt.Sprintf("%s: %s (%s)\n", w.Name, state, w.Path))
		}
		b.send(chatID, sb.String())
	default:
		b.send(chatID, "unknown command - /help")
	}
}
