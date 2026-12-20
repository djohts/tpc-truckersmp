package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/log/v2"
	"github.com/djohts/tpc-truckersmp/updater"
)

var testUpdate = &updater.Update{Current: "v1.0.0", Releases: []updater.Release{
	{Tag: "v1.2.0", Notes: "- Newest change\r\n  - Nested `code`"},
	{Tag: "v1.1.0", Notes: strings.Repeat("- Older change\n", 40) + "- Oldest change"},
}}

func testModel(t *testing.T) model {
	t.Helper()
	logs := newLogBuffer()
	log.SetOutput(logs)
	m := newModel("1.0.0", logs, func() error { return nil })
	return send(m, tea.WindowSizeMsg{Width: 200, Height: 24})
}

// send applies messages without running the commands they return.
func send(m model, msgs ...tea.Msg) model {
	for _, msg := range msgs {
		next, _ := m.Update(msg)
		m = next.(model)
	}
	return m
}

func key(name string) tea.KeyPressMsg {
	switch name {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "left":
		return tea.KeyPressMsg{Code: tea.KeyLeft}
	case "end":
		return tea.KeyPressMsg{Code: tea.KeyEnd}
	case "pgup":
		return tea.KeyPressMsg{Code: tea.KeyPgUp}
	case "ctrl+c":
		return tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	}
	return tea.KeyPressMsg{Code: rune(name[0]), Text: name}
}

func quits(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	_, ok := cmd().(tea.QuitMsg)
	return ok
}

func expect(t *testing.T, m model, want ...string) {
	t.Helper()
	view := m.View().Content
	if height := strings.Count(view, "\n") + 1; height != m.height {
		t.Errorf("view is %d lines high, the window is %d", height, m.height)
	}
	for _, text := range want {
		if !strings.Contains(view, text) {
			t.Errorf("view does not contain %q:\n%s", text, view)
		}
	}
}

func TestNoUpdateOnlyLogs(t *testing.T) {
	m := send(testModel(t), checkedMsg{latest: "v1.0.0"})
	m = send(m, m.logs.wait())
	if m.showUpdate {
		t.Error("the update screen should stay closed")
	}
	expect(t, m, "up to date", "No update available", "v1.0.0")
}

func TestFailedCheckOnlyLogs(t *testing.T) {
	m := send(testModel(t), checkedMsg{err: errors.New("no network")})
	m = send(m, m.logs.wait())
	if m.showUpdate {
		t.Error("the update screen should stay closed")
	}
	expect(t, m, "update check failed", "no network")
}

func TestUpdatePrompt(t *testing.T) {
	installs := 0
	m := testModel(t)
	m.install = func(context.Context, *updater.Update, func(float64)) error { installs++; return nil }
	m = send(m, checkedMsg{latest: "v1.2.0", update: testUpdate})
	expect(t, m, "v1.0.0 → v1.2.0", "• Newest change", "    • Nested", "v1.1.0", "Not now")

	if scrolled := send(m, tea.MouseWheelMsg{Button: tea.MouseWheelDown}); scrolled.changes.YOffset() == 0 {
		t.Error("the mouse wheel should scroll the changes")
	}

	// Every release is in the same list
	for range 50 {
		m = send(m, key("j"))
	}
	expect(t, m, "Oldest change")

	// Enter must not update unless Update was chosen
	if m = send(m, key("enter")); m.showUpdate || m.installing != nil {
		t.Fatal("enter should close the screen while Not now is selected")
	}
	expect(t, m, "u update")

	m = send(m, key("u"), key("left"), key("enter"))
	if m.installing == nil {
		t.Fatal("the update should have started")
	}
	expect(t, m, "esc cancel")

	m = send(m, installedMsg{})
	expect(t, m, "Updated.")
	if _, cmd := m.Update(key("enter")); !quits(cmd) {
		t.Error("enter should exit once updated")
	}
}

func TestFailedInstallReturnsToLog(t *testing.T) {
	m := send(testModel(t), checkedMsg{latest: "v1.2.0", update: testUpdate}, key("y"), installedMsg{errors.New("disk full")})
	m = send(m, m.logs.wait())
	if m.showUpdate || m.installing != nil {
		t.Error("the update screen should have closed")
	}
	expect(t, m, "disk full", "u update")
}

func TestExitWaitsForDownloadToStop(t *testing.T) {
	m := send(testModel(t), checkedMsg{latest: "v1.2.0", update: testUpdate}, key("y"))
	next, cmd := m.Update(key("ctrl+c"))
	if quits(cmd) {
		t.Fatal("exited while the download was still running")
	}
	if _, cmd = next.Update(installedMsg{context.Canceled}); !quits(cmd) {
		t.Error("should exit once the download has stopped")
	}
}

func TestUpdateIsOfferedAfterFatalError(t *testing.T) {
	m := send(testModel(t), stoppedMsg{errors.New("no local profiles found")})
	m = send(m, m.logs.wait())
	expect(t, m, "Stopped working", "no local profiles found")
	if _, cmd := m.Update(key("enter")); !quits(cmd) {
		t.Error("enter should exit after a fatal error")
	}
	expect(t, send(m, checkedMsg{latest: "v1.2.0", update: testUpdate}), "Update available")
}

func TestCrashIsShown(t *testing.T) {
	m := testModel(t)
	m.work = func() error { panic("broken save") }
	m = send(m, m.runWork())
	m = send(m, m.logs.wait())
	expect(t, m, "Stopped working", "crashed: broken save")
}

func TestLogFollowsUnlessScrolledUp(t *testing.T) {
	m := testModel(t)
	for i := range 50 {
		m = send(m, logMsg{fmt.Sprintf("line %d.", i)})
	}
	expect(t, m, "line 49.")

	m = send(m, key("pgup"), logMsg{"line 50."})
	if strings.Contains(m.View().Content, "line 50.") {
		t.Error("the log should not jump while scrolled up")
	}
	expect(t, send(m, key("end")), "line 50.")
}

func TestSmallWindows(t *testing.T) {
	m := send(testModel(t), checkedMsg{latest: "v1.2.0", update: testUpdate})
	for _, size := range []tea.WindowSizeMsg{{Width: 40, Height: 12}, {Width: 20, Height: 8}, {Width: 200, Height: 60}} {
		expect(t, send(m, size))
		expect(t, send(m, size, key("esc")))
	}
	for _, size := range []tea.WindowSizeMsg{{}, {Width: 1, Height: 1}} {
		send(m, size).View()
	}
}
