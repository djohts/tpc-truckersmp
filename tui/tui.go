// Package tui is the app's terminal interface: the log, and the update screen on top of it.
package tui

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"time"

	"charm.land/bubbles/v2/progress"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"charm.land/log/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/djohts/tpc-truckersmp/updater"
)

const maxLogLines = 1000

var (
	titleStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Cyan)
	mutedStyle  = lipgloss.NewStyle().Foreground(lipgloss.BrightBlack)
	codeStyle   = lipgloss.NewStyle().Foreground(lipgloss.Yellow)
	errorStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Red)
	doneStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Green)
	buttonStyle = lipgloss.NewStyle().Padding(0, 2)
	activeStyle = buttonStyle.Bold(true).Reverse(true)
)

var usage = []string{
	"How to use:",
	"  1. Type g_debug_camera 1 in the console (only once)",
	"  2. Press Alt+F12 to save the freecam position",
	"  3. Make a quicksave, then reload it about a second later",
	"     Auto mode makes the quicksave for you",
}

type (
	stoppedMsg struct{ err error }
	checkedMsg struct {
		latest string
		update *updater.Update
		err    error
	}
	installedMsg struct{ err error }
	tickMsg      struct{}
)

// install is a download in progress.
type install struct {
	cancel   context.CancelFunc
	progress atomic.Uint64 // float64 bits
}

type model struct {
	version string
	logs    *logBuffer

	work    func() error
	check   func(ctx context.Context, current string) (string, *updater.Update, error)
	install func(ctx context.Context, update *updater.Update, progress func(float64)) error

	width, height int

	log      viewport.Model
	logLines []string
	stopped  error

	status     string
	update     *updater.Update
	showUpdate bool
	changes    viewport.Model
	accept     bool // the Update button is selected rather than Not now
	installing *install
	installed  bool
	quitting   bool // exit as soon as the download has stopped
}

// Run shows the interface while work runs in the background. Once the user exits, it returns
// the error that stopped work, if any.
func Run(version string, work func() error) error {
	logs := newLogBuffer()
	log.SetOutput(logs)
	// Bubble Tea converts the colors to what the terminal supports
	log.SetColorProfile(colorprofile.TrueColor)

	final, err := tea.NewProgram(newModel(version, logs, work)).Run()
	if errors.Is(err, tea.ErrInterrupted) {
		return nil
	}
	if err != nil {
		// Keep the window open so the crash can be read
		fmt.Print("Press Enter to exit...")
		bufio.NewReader(os.Stdin).ReadBytes('\n')
		return err
	}
	return final.(model).stopped
}

func newModel(version string, logs *logBuffer, work func() error) model {
	m := model{
		version: version,
		logs:    logs,
		work:    work,
		check:   updater.Check,
		install: func(ctx context.Context, update *updater.Update, progress func(float64)) error {
			return update.Install(ctx, progress)
		},
		log:     viewport.New(),
		changes: viewport.New(),
		status:  "checking for updates...",
	}
	m.log.SoftWrap = true
	return m
}

func (m model) Init() tea.Cmd {
	return tea.Batch(
		m.logs.wait,
		m.runWork,
		func() tea.Msg {
			if m.version == "dev" {
				return checkedMsg{}
			}
			latest, update, err := m.check(context.Background(), m.version)
			return checkedMsg{latest, update, err}
		},
	)
}

// runWork turns a crash into an ordinary error, so that it can be read and an update still installed.
func (m model) runWork() (msg tea.Msg) {
	defer func() {
		if r := recover(); r != nil {
			log.Error("Crashed, please report this", "stack", strings.ReplaceAll(string(debug.Stack()), "\t", "  "))
			msg = stoppedMsg{fmt.Errorf("crashed: %v", r)}
		}
	}()
	return stoppedMsg{m.work()}
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	atBottom := m.log.AtBottom()

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.log.SetWidth(m.width)
		m.changes.SetWidth(m.width)
		m.setChanges()

	case logMsg:
		m.logLines = append(m.logLines, msg...)
		m.logLines = m.logLines[max(len(m.logLines)-maxLogLines, 0):]
		m.log.SetContentLines(m.logLines)
		cmd = m.logs.wait

	case stoppedMsg:
		m.stopped = msg.err
		if msg.err != nil {
			log.Error("Fatal error, stopped working", "error", msg.err)
		}

	case checkedMsg:
		m.checked(msg)

	case installedMsg:
		cmd = m.installDone(msg.err)

	case tickMsg:
		if m.installing != nil {
			cmd = tick()
		}

	case tea.MouseWheelMsg:
		if m.showUpdate {
			m.changes, cmd = m.changes.Update(msg)
		}

	case tea.KeyPressMsg:
		if m.showUpdate {
			cmd = m.updateKey(msg)
		} else {
			cmd = m.logKey(msg)
			atBottom = m.log.AtBottom()
		}
	}

	m.log.SetHeight(max(m.height-lipgloss.Height(m.logHeader())-lipgloss.Height(m.logFooter()), 1))
	m.changes.SetHeight(max(m.height-lipgloss.Height(m.updateHeader())-lipgloss.Height(m.updateFooter()), 1))
	if atBottom {
		m.log.GotoBottom()
	}
	return m, cmd
}

func (m *model) setChanges() {
	if m.update != nil && m.width > 0 {
		m.changes.SetContent(renderChanges(m.update.Releases, m.width))
	}
}

func (m *model) checked(msg checkedMsg) {
	switch {
	case msg.err != nil:
		m.status = "update check failed"
		log.Error("Failed to check for updates", "error", msg.err)
	case msg.latest == "":
		m.status = "development build"
		log.Info("Development build, not checking for updates")
	case msg.update == nil:
		m.status = "up to date"
		log.Info("No update available", "latest", msg.latest)
	default:
		m.status = msg.latest + " available"
		log.Info("New version available", "current", msg.update.Current, "latest", msg.latest)
		m.update = msg.update
		m.showUpdate = true
		m.setChanges()
	}
}

func (m *model) logKey(msg tea.KeyPressMsg) tea.Cmd {
	switch msg.String() {
	case "ctrl+c":
		return tea.Quit
	case "enter":
		if m.stopped != nil {
			return tea.Quit
		}
	case "u":
		if m.update != nil {
			m.showUpdate = true
			m.accept = false
		}
		return nil
	case "home":
		m.log.GotoTop()
	case "end":
		m.log.GotoBottom()
	}
	var cmd tea.Cmd
	m.log, cmd = m.log.Update(msg)
	return cmd
}

func (m *model) updateKey(msg tea.KeyPressMsg) tea.Cmd {
	key := msg.String()

	switch {
	case m.installed:
		if key == "enter" || key == "esc" || key == "ctrl+c" {
			return tea.Quit
		}
	case m.installing != nil:
		// Wait for the download to stop, so it can't be cut off while swapping the files
		if key == "esc" || key == "ctrl+c" {
			m.quitting = m.quitting || key == "ctrl+c"
			m.installing.cancel()
			return nil
		}
	default:
		switch key {
		case "ctrl+c":
			return tea.Quit
		case "left", "right", "tab", "shift+tab", "h", "l":
			m.accept = !m.accept
			return nil
		case "n", "esc":
			m.showUpdate = false
			return nil
		case "y":
			return m.startInstall()
		case "enter":
			if m.accept {
				return m.startInstall()
			}
			m.showUpdate = false
			return nil
		}
	}

	var cmd tea.Cmd
	m.changes, cmd = m.changes.Update(msg)
	return cmd
}

func (m *model) startInstall() tea.Cmd {
	ctx, cancel := context.WithCancel(context.Background())
	current := &install{cancel: cancel}
	m.installing = current
	log.Info("Updating", "version", m.update.Latest())

	update, run := m.update, m.install
	return tea.Batch(tick(), func() tea.Msg {
		defer cancel()
		return installedMsg{run(ctx, update, func(done float64) {
			current.progress.Store(math.Float64bits(done))
		})}
	})
}

func (m *model) installDone(err error) tea.Cmd {
	m.installing = nil
	switch {
	case err == nil:
		m.installed = true
		log.Info("Updated successfully, restart the app to use it", "version", m.update.Latest())
	case errors.Is(err, context.Canceled):
		m.showUpdate = false
		log.Warn("Update cancelled")
	default:
		m.showUpdate = false
		log.Error("Failed to update. Please download the latest release from GitHub manually, and DM me on Discord if you want this fixed.", "error", err)
	}
	if m.quitting {
		return tea.Quit
	}
	return nil
}

func tick() tea.Cmd {
	return tea.Tick(100*time.Millisecond, func(time.Time) tea.Msg { return tickMsg{} })
}

func (m model) View() tea.View {
	parts := []string{m.logHeader(), m.log.View(), m.logFooter()}
	if m.showUpdate {
		parts = []string{m.updateHeader(), m.changes.View(), m.updateFooter()}
	}

	v := tea.NewView(strings.Join(parts, "\n"))
	v.AltScreen = true
	v.WindowTitle = "TPC for TruckersMP"
	if m.showUpdate {
		// Left off for the log, where it would get in the way of selecting text
		v.MouseMode = tea.MouseModeCellMotion
	}
	return v
}

func (m model) rule() string {
	return mutedStyle.Render(strings.Repeat("─", max(m.width, 0)))
}

func (m model) logHeader() string {
	lines := []string{
		titleStyle.Render("TPC for TruckersMP") + " " + m.version + mutedStyle.Render(" · "+m.status),
		mutedStyle.Render("https://github.com/djohts/tpc-truckersmp"),
	}
	if m.height >= 20 {
		lines = append(lines, "")
		lines = append(lines, usage...)
	}
	return strings.Join(append(lines, m.rule()), "\n")
}

func (m model) logFooter() string {
	var keys []string
	if m.log.TotalLineCount() > m.log.Height() {
		keys = append(keys, "↑/↓ scroll")
	}
	if m.update != nil {
		keys = append(keys, "u update")
	}
	if m.stopped != nil {
		return m.rule() + "\n" + errorStyle.Render("Stopped working") + mutedStyle.Render(" · "+strings.Join(append(keys, "enter exit"), " · "))
	}
	return m.rule() + "\n" + mutedStyle.Render(strings.Join(append(keys, "ctrl+c exit"), " · "))
}

func (m model) updateHeader() string {
	title := titleStyle.Render("Update available")
	if m.update != nil {
		title += " " + m.update.Current + " → " + m.update.Latest()
	}
	return title + "\n" + m.rule()
}

func (m model) updateFooter() string {
	var state, keys string
	switch {
	case m.installed:
		state = doneStyle.Render("Updated.") + " Start the app again to use the new version."
		keys = "enter exit"
	case m.installing != nil:
		bar := progress.New(progress.WithDefaultBlend(), progress.WithWidth(min(max(m.width, 10), 75)))
		state = bar.ViewAs(math.Float64frombits(m.installing.progress.Load()))
		keys = "esc cancel"
	default:
		yes, no := buttonStyle, activeStyle
		if m.accept {
			yes, no = activeStyle, buttonStyle
		}
		state = yes.Render("Update") + " " + no.Render("Not now")
		keys = "←/→ choose · enter confirm · esc not now"
	}
	if m.changes.TotalLineCount() > m.changes.Height() {
		keys = "↑/↓ scroll · " + keys
	}
	return m.rule() + "\n" + state + "\n" + mutedStyle.Render(keys)
}
