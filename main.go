package main

// laptopctl: one exe to watch and drive this laptop - from the desk (TUI) or
// from the phone (Telegram bot). All actions are local; the bot only talks to
// Telegram's API and only for allow-listed chats.

import (
	"context"
	"fmt"
	"os"

	tea "github.com/charmbracelet/bubbletea"
)

func main() {
	cfg := loadConfig()
	wd := NewWatchdog(cfg)
	bot := NewBot(cfg, wd)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wd.SetAlert(func(text string) {
		if bot.ready() {
			bot.broadcast(text)
		}
	})
	go wd.Run(ctx)

	// The bot starts automatically when a token is configured.
	if bot.ready() && cfg.BotEnabled {
		go bot.Run(ctx)
	}

	// Headless one-shot modes: clean, bin, lock, ps.
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "clean":
			freed, removed, skipped, _ := cleanTemp()
			fmt.Printf("temp cleaned: %d file(s), %.0f MB freed, %d skipped (in use or recent)\n", removed, freed, skipped)
			return
		case "bin":
			if err := emptyRecycleBin(); err != nil {
				fmt.Println("recycle bin:", err)
			} else {
				fmt.Println("recycle bin emptied")
			}
			return
		case "lock":
			if err := lockWorkstation(); err != nil {
				fmt.Println("lock failed:", err)
			}
			return
		case "ps":
			procs, err := listProcesses()
			if err != nil {
				fmt.Println("process list failed:", err)
				return
			}
			for i, p := range procs {
				if i >= 20 {
					break
				}
				fmt.Printf("%-26s pid %-7d mem %6.0f MB\n", p.Name, p.PID, float64(p.Memory)/1024/1024)
			}
			return
		case "photo":
			path := "photo.png"
			if len(os.Args) > 2 {
				path = os.Args[2]
			}
			if err := photoCapture(path); err != nil {
				fmt.Println(err)
				return
			}
			fmt.Println("saved", path)
			return
		case "listen":
			secs := 3
			if len(os.Args) > 2 {
				fmt.Sscanf(os.Args[2], "%d", &secs)
			}
			path := "mic.wav"
			if len(os.Args) > 3 {
				path = os.Args[3]
			}
			if err := recordWav(secs, path); err != nil {
				fmt.Println(err)
				return
			}
			fmt.Println("saved", path)
			return
		}
	}

	// --bot: headless mode for a background/scheduled instance.
	if len(os.Args) > 1 && os.Args[1] == "--bot" {
		if !bot.ready() {
			fmt.Fprintln(os.Stderr, "no Telegram token configured (", configPath(), ")")
			os.Exit(1)
		}
		fmt.Println("laptopctl bot mode - polling Telegram. Ctrl+C to stop.")
		<-ctx.Done()
		return
	}

	m := newModel(cfg, wd, bot)
	setupConsole("Laptop Control", int16(cfg.ConsoleCols), int16(cfg.ConsoleRows))
	p := tea.NewProgram(m, tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	// Remember the window size the user left it at.
	if cols, rows := consoleSize(); cols > 0 && rows > 0 {
		cfg.ConsoleCols, cfg.ConsoleRows = int(cols), int(rows)
		_ = cfg.save()
	}
}
