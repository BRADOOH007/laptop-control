package main

// TUI: menu of laptop actions, a process list with kill/refresh, the Telegram
// bot setup, and the watchdog list.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type screen int

const (
	scrMenu screen = iota
	scrProcs
	scrBot
	scrWatch
	scrGroups
)

var (
	titleStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("51"))
	selStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("51"))
	dimStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("245"))
	okStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("42"))
	errStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("196"))
)

var menuItems = []string{
	"Processes - see, kill, start",
	"Clean temp files",
	"Empty recycle bin",
	"Lock computer",
	"Screenshot - save to disk",
	"Locate laptop - Wi-Fi position",
	"Groups - start/stop bot sets",
	"Telegram bot - phone control",
	"Watchdog - keep bots running",
	"Auto-start at login - toggle",
	"Quit",
}

type procsMsg []ProcInfo
type statusMsg string
type errMsg string
type watchMsg string

type model struct {
	cfg    *Config
	wd     *Watchdog
	bot    *Bot
	botCtx context.CancelFunc

	screen screen
	cursor int
	procs  []ProcInfo
	procIx int
	status string
	err    bool

	token     textinput.Model
	watchName textinput.Model
	watchPath textinput.Model
	watchIx   int
	watchAdd  bool
	appPath   textinput.Model
	starting  bool
	groupIx   int
	w, h      int
}

func newModel(cfg *Config, wd *Watchdog, bot *Bot) *model {
	tok := textinput.New()
	tok.Placeholder = "bot token from BotFather"
	tok.Width = 60
	tok.SetValue(cfg.TelegramToken)
	wn := textinput.New()
	wn.Placeholder = "process name, e.g. mybot"
	wn.Width = 30
	wp := textinput.New()
	wp.Placeholder = "full path to the exe"
	wp.Width = 60
	ap := textinput.New()
	ap.Placeholder = "full path of the app to start, e.g. C:\\tools\\mybot.exe"
	ap.Width = 60
	return &model{cfg: cfg, wd: wd, bot: bot, token: tok, watchName: wn, watchPath: wp, appPath: ap}
}

func waitWatch(ch chan string) tea.Cmd {
	return func() tea.Msg { return watchMsg(<-ch) }
}

func (m *model) Init() tea.Cmd { return waitWatch(m.wd.Events) }

func refreshProcs() tea.Cmd {
	return func() tea.Msg {
		procs, err := listProcesses()
		if err != nil {
			return statusMsg("process list failed: " + err.Error())
		}
		return procsMsg(procs)
	}
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		return m, nil
	case tea.KeyMsg:
		return m.handleKey(msg)
	case procsMsg:
		m.procs = []ProcInfo(msg)
		if m.procIx >= len(m.procs) {
			m.procIx = 0
		}
		return m, nil
	case statusMsg:
		m.status = string(msg)
		m.err = false
		return m, nil
	case errMsg:
		m.status = string(msg)
		m.err = true
		return m, nil
	case watchMsg:
		m.status = string(msg)
		m.err = false
		return m, waitWatch(m.wd.Events)
	}
	return m, nil
}

func (m *model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "ctrl+c" {
		if m.botCtx != nil {
			m.botCtx()
		}
		return m, tea.Quit
	}
	switch m.screen {
	case scrMenu:
		switch key {
		case "up", "k":
			if m.cursor > 0 {
				m.cursor--
			}
		case "down", "j":
			if m.cursor < len(menuItems)-1 {
				m.cursor++
			}
		case "enter":
			return m.menuAction()
		case "q":
			return m, tea.Quit
		}
	case scrProcs:
		if m.starting {
			switch key {
			case "esc":
				m.starting = false
				m.appPath.Blur()
				m.status = "start cancelled"
				return m, nil
			case "enter", "ctrl+s":
				path := strings.TrimSpace(m.appPath.Value())
				m.starting = false
				m.appPath.Blur()
				if path == "" {
					m.status, m.err = "start needs a full path", true
					return m, nil
				}
				if err := startApp(path); err != nil {
					m.status, m.err = "start failed: "+err.Error(), true
				} else {
					m.status, m.err = "started: "+path, false
				}
				return m, refreshProcs()
			}
			var cmd tea.Cmd
			m.appPath, cmd = m.appPath.Update(msg)
			return m, cmd
		}
		switch key {
		case "esc":
			m.screen = scrMenu
		case "up", "k":
			if m.procIx > 0 {
				m.procIx--
			}
		case "down", "j":
			if m.procIx < len(m.procs)-1 {
				m.procIx++
			}
		case "r":
			return m, refreshProcs()
		case "s":
			m.starting = true
			m.appPath.SetValue("")
			m.appPath.Focus()
			return m, nil
		case "x", "delete":
			if len(m.procs) > 0 {
				p := m.procs[m.procIx]
				if err := killProcess(p.PID); err != nil {
					m.status, m.err = "kill failed: "+err.Error(), true
				} else {
					m.status, m.err = fmt.Sprintf("killed %s (pid %d)", p.Name, p.PID), false
				}
				return m, refreshProcs()
			}
		}
	case scrBot:
		if key == "esc" {
			m.screen = scrMenu
			return m, nil
		}
		if key == "ctrl+s" {
			m.cfg.TelegramToken = strings.TrimSpace(m.token.Value())
			m.bot = NewBot(m.cfg, m.wd)
			if err := m.cfg.save(); err != nil {
				m.status, m.err = "save failed: "+err.Error(), true
				return m, nil
			}
			m.status, m.err = "token saved", false
			return m, nil
		}
		if key == "t" {
			m.toggleBot()
			return m, nil
		}
		if key == "a" {
			if autoStartInstalled() {
				_ = setAutoStart(false)
				m.status = "auto-start at login: off"
			} else {
				if err := setAutoStart(true); err != nil {
					m.status, m.err = "autostart failed: "+err.Error(), true
				} else {
					m.status = "auto-start at login: on"
				}
			}
			return m, nil
		}
		var cmd tea.Cmd
		m.token, cmd = m.token.Update(msg)
		return m, cmd
	case scrWatch:
		if key == "esc" {
			m.screen = scrMenu
			if m.watchAdd {
				m.watchAdd = false
				return m, nil
			}
			return m, nil
		}
		if m.watchAdd {
			if key == "ctrl+s" {
				name := strings.TrimSpace(m.watchName.Value())
				path := strings.TrimSpace(m.watchPath.Value())
				if name != "" && path != "" {
					m.cfg.Watch = append(m.cfg.Watch, WatchItem{Name: name, Path: path})
					_ = m.cfg.save()
					m.status = "watching " + name
				}
				m.watchAdd = false
				return m, nil
			}
			if key == "tab" {
				if m.watchName.Focused() {
					m.watchName.Blur()
					m.watchPath.Focus()
				} else {
					m.watchPath.Blur()
					m.watchName.Focus()
				}
				return m, nil
			}
			var cmd tea.Cmd
			if m.watchName.Focused() {
				m.watchName, cmd = m.watchName.Update(msg)
			} else {
				m.watchPath, cmd = m.watchPath.Update(msg)
			}
			return m, cmd
		}
		switch key {
		case "up", "k":
			if m.watchIx > 0 {
				m.watchIx--
			}
		case "down", "j":
			if m.watchIx < len(m.cfg.Watch)-1 {
				m.watchIx++
			}
		case "a":
			m.watchAdd = true
			m.watchName.Focus()
			m.watchPath.Blur()
		case "d":
			if len(m.cfg.Watch) > 0 && m.watchIx < len(m.cfg.Watch) {
				name := m.cfg.Watch[m.watchIx].Name
				m.cfg.Watch = append(m.cfg.Watch[:m.watchIx], m.cfg.Watch[m.watchIx+1:]...)
				_ = m.cfg.save()
				if m.watchIx >= len(m.cfg.Watch) && m.watchIx > 0 {
					m.watchIx--
				}
				m.status = "unwatched " + name
			}
		}
	case scrGroups:
		names := m.groupNames()
		switch key {
		case "esc":
			m.screen = scrMenu
		case "up", "k":
			if m.groupIx > 0 {
				m.groupIx--
			}
		case "down", "j":
			if m.groupIx < len(names)-1 {
				m.groupIx++
			}
		case "s":
			if len(names) > 0 {
				name := names[m.groupIx]
				ok := 0
				for _, p := range m.cfg.Groups[name] {
					if startApp(p) == nil {
						ok++
					}
				}
				m.status, m.err = fmt.Sprintf("group %s: started %d/%d", name, ok, len(m.cfg.Groups[name])), false
			}
		case "x":
			if len(names) > 0 {
				name := names[m.groupIx]
				killed := 0
				for _, p := range m.cfg.Groups[name] {
					killed += killByName(filepath.Base(p))
				}
				m.status, m.err = fmt.Sprintf("group %s: stopped %d process(es)", name, killed), false
			}
		}
	}
	return m, nil
}

func (m *model) groupNames() []string {
	names := make([]string, 0, len(m.cfg.Groups))
	for n := range m.cfg.Groups {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func (m *model) toggleBot() {
	if m.botCtx != nil {
		m.botCtx()
		m.botCtx = nil
		m.status = "Telegram bot stopped"
		return
	}
	if !m.bot.ready() {
		m.status, m.err = "set a bot token first (the bot needs one)", true
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.botCtx = cancel
	go m.bot.Run(ctx)
	m.status = "Telegram bot polling - message it from your phone"
	m.err = false
}

func (m *model) menuAction() (tea.Model, tea.Cmd) {
	switch m.cursor {
	case 0:
		m.screen = scrProcs
		m.procIx = 0
		return m, refreshProcs()
	case 1:
		m.status, m.err = "cleaning temp files... (can take minutes)", false
		return m, func() tea.Msg {
			freed, removed, skipped, _ := cleanTemp()
			return statusMsg(fmt.Sprintf("temp cleaned: %d file(s), %.0f MB freed, %d skipped (in use or recent)", removed, freed, skipped))
		}
	case 2:
		m.status, m.err = "emptying recycle bin...", false
		return m, func() tea.Msg {
			if err := emptyRecycleBin(); err != nil {
				return errMsg("recycle bin: " + err.Error())
			}
			return statusMsg("recycle bin emptied")
		}
	case 3:
		if err := lockWorkstation(); err != nil {
			m.status, m.err = "lock failed: "+err.Error(), true
		} else {
			m.status, m.err = "computer locked - unlock to come back", false
		}
	case 4:
		m.status, m.err = "taking screenshot...", false
		return m, func() tea.Msg {
			dir := filepath.Join(filepath.Dir(configPath()), "screens")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return errMsg("screenshot: " + err.Error())
			}
			path := filepath.Join(dir, "screen_"+time.Now().Format("20060102_150405")+".png")
			if err := screenshot(path); err != nil {
				return errMsg(err.Error())
			}
			return statusMsg("screenshot saved: " + path)
		}
	case 5:
		m.status, m.err = "resolving location...", false
		return m, func() tea.Msg {
			lat, lon, acc, err := wifiLocation()
			if err != nil {
				ilat, ilon, label, ierr := ipLocation()
				if ierr != nil {
					return errMsg("locate failed: " + err.Error())
				}
				return statusMsg(fmt.Sprintf("approximate (IP): %s %.4f, %.4f %s", label, ilat, ilon, mapsLink(ilat, ilon)))
			}
			return statusMsg(fmt.Sprintf("location: %.5f, %.5f (±%.0fm) %s", lat, lon, acc, mapsLink(lat, lon)))
		}
	case 6:
		m.screen = scrGroups
		m.groupIx = 0
		return m, nil
	case 7:
		m.screen = scrBot
		m.token.Focus()
		return m, nil
	case 8:
		m.screen = scrWatch
		return m, nil
	case 9:
		if autoStartInstalled() {
			if err := setAutoStart(false); err != nil {
				m.status, m.err = "autostart failed: "+err.Error(), true
			} else {
				m.status, m.err = "auto-start at login: off", false
			}
		} else if err := setAutoStart(true); err != nil {
			m.status, m.err = "autostart failed: "+err.Error(), true
		} else {
			m.status, m.err = "auto-start at login: on", false
		}
	case 10:
		if m.botCtx != nil {
			m.botCtx()
		}
		return m, tea.Quit
	}
	return m, nil
}

func (m *model) View() string {
	b := strings.Builder{}
	switch m.screen {
	case scrMenu:
		b.WriteString(titleStyle.Render("   ______________________") + "\n")
		b.WriteString(titleStyle.Render("  |  >_   Laptop Control |") + "\n")
		b.WriteString(titleStyle.Render("  |______________________|") + "\n\n")
		for i, item := range menuItems {
			prefix := "  "
			style := dimStyle
			if i == m.cursor {
				prefix = "> "
				style = selStyle
			}
			b.WriteString(style.Render(prefix+item) + "\n")
		}
		b.WriteString("\n" + dimStyle.Render("up/down: select - enter: run - q: quit"))
	case scrProcs:
		b.WriteString(titleStyle.Render("Processes (sorted by memory)") + "\n\n")
		if m.starting {
			b.WriteString("Start app: " + m.appPath.View() + "\n")
			b.WriteString("\n" + dimStyle.Render("enter: start - esc: cancel"))
			break
		}
		visible := m.height() - 6
		start := 0
		if m.procIx >= visible {
			start = m.procIx - visible + 1
		}
		end := start + visible
		if end > len(m.procs) {
			end = len(m.procs)
		}
		for i := start; i < end; i++ {
			p := m.procs[i]
			line := fmt.Sprintf("%-26s pid %-7d mem %6.0f MB", p.Name, p.PID, float64(p.Memory)/1024/1024)
			if i == m.procIx {
				b.WriteString(selStyle.Render("> "+line) + "\n")
			} else {
				b.WriteString("  " + line + "\n")
			}
		}
		b.WriteString("\n" + dimStyle.Render("up/down: select - x: kill - s: start app - r: refresh - esc: back"))
	case scrBot:
		b.WriteString(titleStyle.Render("Telegram bot (phone control)") + "\n\n")
		b.WriteString("Bot token: " + m.token.View() + "\n\n")
		state := "stopped"
		if m.botCtx != nil {
			state = "polling"
		}
		b.WriteString(fmt.Sprintf("State: %s\n", state))
		b.WriteString(fmt.Sprintf("Authorized chats: %v\n", m.cfg.AllowedChats))
		b.WriteString("\n" + dimStyle.Render("ctrl+s: save token - t: start/stop - a: toggle auto-start at login - esc: back"))
		b.WriteString("\n" + dimStyle.Render("Create a bot with @BotFather, paste its token here, start it, then message it once - it replies with your chat id, which you authorize here or in the config file."))
	case scrWatch:
		b.WriteString(titleStyle.Render("Watchdog - keep bots running") + "\n\n")
		if m.watchAdd {
			b.WriteString("Name: " + m.watchName.View() + "\n")
			b.WriteString("Path: " + m.watchPath.View() + "\n")
			b.WriteString("\n" + dimStyle.Render("tab: switch field - ctrl+s: add - esc: cancel"))
		} else if len(m.cfg.Watch) == 0 {
			b.WriteString(dimStyle.Render("  (nothing watched yet)") + "\n")
		} else {
			for i, w := range m.cfg.Watch {
				state := "down"
				if processRunning(w.Name) {
					state = "running"
				}
				line := fmt.Sprintf("%-20s %-8s %s", w.Name, state, w.Path)
				if i == m.watchIx {
					b.WriteString(selStyle.Render("> "+line) + "\n")
				} else {
					b.WriteString("  " + line + "\n")
				}
			}
		}
		if !m.watchAdd {
			b.WriteString("\n" + dimStyle.Render("a: add - d: remove - esc: back"))
		}
	case scrGroups:
		b.WriteString(titleStyle.Render("Groups - start/stop bot sets") + "\n\n")
		names := m.groupNames()
		if len(names) == 0 {
			b.WriteString(dimStyle.Render("  (no groups yet - add from Telegram: /group <name> <path>)") + "\n")
		}
		for i, name := range names {
			paths := m.cfg.Groups[name]
			running := 0
			for _, p := range paths {
				if processRunning(filepath.Base(p)) {
					running++
				}
			}
			line := fmt.Sprintf("%-16s %d running / %d", name, running, len(paths))
			if i == m.groupIx {
				b.WriteString(selStyle.Render("> "+line) + "\n")
			} else {
				b.WriteString("  " + line + "\n")
			}
		}
		b.WriteString("\n" + dimStyle.Render("up/down: select - s: start all - x: stop all - esc: back"))
	}
	if m.status != "" {
		b.WriteString("\n\n")
		if m.err {
			b.WriteString(errStyle.Render(m.status))
		} else {
			b.WriteString(okStyle.Render(m.status))
		}
	}
	return b.String()
}

func (m *model) height() int {
	if m.h <= 0 {
		return 30
	}
	return m.h
}

var _ = context.Background
